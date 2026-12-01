package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/inbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Structured decisions (KYRO-86). A decision is asked by a comment that
// mentions its recipient, so the comment's mention row is the decision's open
// inbox request: the inbox archive lock, tabs and close rules apply to it
// unchanged. The decision record adds the question, up to two options and the
// asker's pick, and records which option answered it.

const (
	maxDecisionOptions   = 2
	maxDecisionQuestion  = 300
	maxDecisionOptionLen = 200
)

// IssueDecisionResponse is one decision. Pick and AnswerOption are 1-based
// indexes into Options.
type IssueDecisionResponse struct {
	ID           string   `json:"id"`
	IssueID      string   `json:"issue_id"`
	CommentID    string   `json:"comment_id"`
	AskerType    string   `json:"asker_type"`
	AskerID      string   `json:"asker_id"`
	RecipientID  string   `json:"recipient_id"`
	Question     string   `json:"question"`
	Options      []string `json:"options"`
	Pick         *int     `json:"pick"`
	State        string   `json:"state"`
	AnswerOption *int     `json:"answer_option"`
	Answer       *string  `json:"answer"`
	CreatedAt    string   `json:"created_at"`
	ClosedAt     *string  `json:"closed_at"`
}

func int2ToPtr(v pgtype.Int2) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int16)
	return &n
}

func decisionToResponse(d db.IssueDecision) IssueDecisionResponse {
	options := d.Options
	if options == nil {
		options = []string{}
	}
	return IssueDecisionResponse{
		ID: uuidToString(d.ID), IssueID: uuidToString(d.IssueID), CommentID: uuidToString(d.CommentID),
		AskerType: d.AskerType, AskerID: uuidToString(d.AskerID), RecipientID: uuidToString(d.RecipientID),
		Question: d.Question, Options: options, Pick: int2ToPtr(d.Pick), State: d.State,
		AnswerOption: int2ToPtr(d.AnswerOption), Answer: textToPtr(d.Answer),
		CreatedAt: timestampToString(d.CreatedAt), ClosedAt: timestampToPtr(d.ClosedAt),
	}
}

// commentWriteHook runs inside the transaction that writes a comment, after
// the comment row, so a decision and the comment that carries it commit or
// roll back together. CreateComment reads it from the request context.
type commentWriteHook func(ctx context.Context, q *db.Queries, c db.Comment) error

type commentWriteHookKey struct{}

// decisionRecipientKey carries, through CreateComment, the member a
// decision's comment asks; CreateComment puts it on the comment:created event
// (DecisionRecipientPayloadKey).
type decisionRecipientKey struct{}

// DecisionRecipientPayloadKey on a comment:created event names the member the
// comment asks a decision of. The ask already delivered their request with
// the comment, so the mention fanout skips them without a lookup that could
// fail and deliver it twice.
const DecisionRecipientPayloadKey = "decision_recipient_id"

// decisionRecipientOf is the member the comment being written asks a
// decision of, or "".
func decisionRecipientOf(r *http.Request) string {
	id, _ := r.Context().Value(decisionRecipientKey{}).(string)
	return id
}

// afterCommentWrite is CreateComment's in-transaction step after the comment
// row: the inbox request answer, the caller's hook, if any, then the
// structured decisions the comment answers. Every write that settles a decision
// commits with the comment that settles it. settled collects the inbox
// requests answered here, for their events after commit.
func afterCommentWrite(r *http.Request, q *db.Queries, c db.Comment, item *db.InboxItem, content string, settled *[]db.AnswerInboxRequestsForCommentsRow) error {
	*settled = nil
	if item != nil {
		if err := lockDecisionOfRequest(r.Context(), q, *item); err != nil {
			return err
		}
	}
	if err := answerInboxRequestWith(r.Context(), q, item, content); err != nil {
		return err
	}
	if hook, ok := r.Context().Value(commentWriteHookKey{}).(commentWriteHook); ok {
		// A decision action's comment (an option, a close note, a question)
		// settles only its own decision, through the hook.
		return hook(r.Context(), q, c)
	}
	// A reply sent from a request's card answers that request's question only.
	var target pgtype.UUID
	if item != nil {
		target, _ = requestCommentID(*item)
	}
	return answerDecisionsForComment(r, q, c, target, content, settled)
}

// isDecisionActionComment reports whether the comment being written is posted
// by a decision action (ask, answer, decline) rather than typed by its author.
func isDecisionActionComment(r *http.Request) bool {
	_, ok := r.Context().Value(commentWriteHookKey{}).(commentWriteHook)
	return ok
}

// answerDecisionsForComment answers, in free text, the open decision asked of
// a member in the one comment their comment answers: target, the question of
// the card it was sent from, when valid, else the nearest question above it
// (reply_request_comment_id), as for their mention requests. Their other open
// decisions on the issue stay open. A machine credential that resolves to the
// member, and any agent, settle nothing.
func answerDecisionsForComment(r *http.Request, q *db.Queries, c db.Comment, target pgtype.UUID, content string, settled *[]db.AnswerInboxRequestsForCommentsRow) error {
	if c.AuthorType != "member" || isMachineCredentialActor(r) {
		return nil
	}
	open, err := q.LockOpenIssueDecisionsForRecipient(r.Context(), db.LockOpenIssueDecisionsForRecipientParams{
		WorkspaceID: c.WorkspaceID, IssueID: c.IssueID, RecipientID: c.AuthorID, AskedBefore: c.CreatedAt, ReplyID: c.ID, TargetCommentID: target,
	})
	if err != nil || len(open) == 0 {
		return err
	}
	answer := inbox.AnswerText(content)
	commentIDs := make([]string, 0, len(open))
	for _, d := range open {
		if _, err := q.AnswerIssueDecision(r.Context(), db.AnswerIssueDecisionParams{
			ID: d.ID, WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, Answer: answer,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		commentIDs = append(commentIDs, uuidToString(d.CommentID))
	}
	rows, err := q.AnswerInboxRequestsForComments(r.Context(), db.AnswerInboxRequestsForCommentsParams{
		WorkspaceID: c.WorkspaceID, RecipientID: c.AuthorID, CommentIds: commentIDs, Answer: answer,
	})
	*settled = rows
	return err
}

// requestCommentID is the comment a mention request was raised in, read from
// its details; false for any other request.
func requestCommentID(item db.InboxItem) (pgtype.UUID, bool) {
	var d struct {
		CommentID string `json:"comment_id"`
	}
	var id pgtype.UUID
	if item.Type != "mentioned" || json.Unmarshal(item.Details, &d) != nil || d.CommentID == "" || id.Scan(d.CommentID) != nil {
		return pgtype.UUID{}, false
	}
	return id, true
}

// decisionOfRequest is the structured decision an inbox request stands for:
// one its comment asks of that same recipient. found is false only when there
// is none; a failed read is an error, so no guard is skipped on it.
func decisionOfRequest(ctx context.Context, q *db.Queries, item db.InboxItem) (d db.IssueDecision, found bool, err error) {
	commentID, ok := requestCommentID(item)
	if !ok {
		return db.IssueDecision{}, false, nil
	}
	d, err = q.GetIssueDecisionByComment(ctx, db.GetIssueDecisionByCommentParams{
		WorkspaceID: item.WorkspaceID, CommentID: commentID, RecipientID: item.RecipientID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.IssueDecision{}, false, nil
	}
	return d, err == nil, err
}

// lockDecisionOfRequest locks the decision an inbox request stands for, if
// any, before the request is written: every path takes a decision before its
// request, so concurrent writers queue instead of deadlocking.
func lockDecisionOfRequest(ctx context.Context, q *db.Queries, item db.InboxItem) error {
	commentID, ok := requestCommentID(item)
	if !ok {
		return nil
	}
	_, err := q.LockIssueDecisionForComment(ctx, db.LockIssueDecisionForCommentParams{
		WorkspaceID: item.WorkspaceID, CommentID: commentID, RecipientID: item.RecipientID,
	})
	return err
}

// declineResolvedDecisions runs in the transaction that resolves a thread:
// when the recipient resolves it in person, their open decisions asked in it
// are declined and their requests closed with them. An agent, or a machine
// credential acting for the member, resolving the thread settles nothing.
func declineResolvedDecisions(r *http.Request, q *db.Queries, c db.Comment, actorType, actorID string) ([]db.CloseInboxRequestsForCommentRow, error) {
	if actorType != "member" || isMachineCredentialActor(r) {
		return nil, nil
	}
	declined, err := q.DeclineIssueDecisionsInThreadForRecipient(r.Context(), db.DeclineIssueDecisionsInThreadForRecipientParams{
		WorkspaceID: c.WorkspaceID, IssueID: c.IssueID, RecipientID: parseUUID(actorID), CommentID: c.ID,
	})
	if err != nil {
		return nil, err
	}
	var closed []db.CloseInboxRequestsForCommentRow
	for _, d := range declined {
		rows, err := q.CloseInboxRequestsForComment(r.Context(), db.CloseInboxRequestsForCommentParams{
			WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, CommentID: uuidToString(d.CommentID),
		})
		if err != nil {
			return nil, err
		}
		closed = append(closed, rows...)
	}
	return closed, nil
}

// capturedResponse buffers what CreateComment writes, so a decision endpoint
// can answer with the decision on success and pass any refusal through as is.
type capturedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *capturedResponse) Header() http.Header         { return c.header }
func (c *capturedResponse) Write(b []byte) (int, error) { return c.body.Write(b) }
func (c *capturedResponse) WriteHeader(status int)      { c.status = status }

func (c *capturedResponse) ok() bool {
	return c.status == http.StatusOK || c.status == http.StatusCreated
}

func (c *capturedResponse) passThrough(w http.ResponseWriter) {
	for k, v := range c.header {
		w.Header()[k] = v
	}
	w.WriteHeader(c.status)
	_, _ = w.Write(c.body.Bytes())
}

// postDecisionComment posts req as a comment on the issue through
// CreateComment, so mentions, notifications, agent triggers and
// Idempotency-Key replay behave as for any comment, with hook inside its
// transaction. It returns the comment id on success; otherwise it has written
// CreateComment's response and returns false.
func (h *Handler) postDecisionComment(w http.ResponseWriter, r *http.Request, req CreateCommentRequest, hook commentWriteHook, recipientID ...string) (string, bool) {
	body, err := json.Marshal(req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode comment")
		return "", false
	}
	var hookErr error
	recorded := commentWriteHook(func(ctx context.Context, q *db.Queries, c db.Comment) error {
		hookErr = hook(ctx, q, c)
		return hookErr
	})
	ctx := context.WithValue(r.Context(), commentWriteHookKey{}, recorded)
	if len(recipientID) > 0 {
		ctx = context.WithValue(ctx, decisionRecipientKey{}, recipientID[0])
	}
	inner := r.Clone(ctx)
	inner.Body = io.NopCloser(bytes.NewReader(body))
	inner.ContentLength = int64(len(body))
	rec := &capturedResponse{header: http.Header{}, status: http.StatusOK}
	h.CreateComment(rec, inner)
	if !rec.ok() {
		// The hook refused the write, so the comment rolled back with it.
		var refusal *decisionRefusal
		if errors.As(hookErr, &refusal) {
			writeError(w, refusal.status, refusal.msg)
		} else {
			rec.passThrough(w)
		}
		return "", false
	}
	var c struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(rec.body.Bytes(), &c) != nil || c.ID == "" {
		writeError(w, http.StatusInternalServerError, "failed to read the posted comment")
		return "", false
	}
	return c.ID, true
}

// decisionRefusal is a hook error that rolls the comment back and answers the
// caller with status and msg instead of CreateComment's 500.
type decisionRefusal struct {
	status int
	msg    string
}

func (e *decisionRefusal) Error() string { return e.msg }

type AskIssueDecisionRequest struct {
	RecipientID string   `json:"recipient_id"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	// Pick is the asker's pick, a 1-based index into Options.
	Pick *int `json:"pick"`
	// ParentID posts the question as a reply, as a comment-triggered agent
	// task must.
	ParentID *string `json:"parent_id"`
}

func singleLine(s string) bool { return !strings.ContainsAny(s, "\r\n") }

// inertLabel reports whether an option can be copied as is into the
// recipient's reply without steering it: no Markdown link or mention, which
// comment routing would act on before the reply goes to the asker, and no
// leading "/", which reads as a command such as /note.
func inertLabel(s string) bool {
	return !strings.ContainsAny(s, "[]") && !strings.Contains(s, "://") && !strings.HasPrefix(s, "/")
}

// decisionComment is the comment that asks the decision: it mentions the
// recipient, so their inbox gets the request, and lists the options. Plain
// text, so the inbox row's one-line preview reads as written.
func decisionComment(recipientID, recipientName, question string, options []string, pick *int) string {
	var b strings.Builder
	name := strings.NewReplacer("[", "", "]", "").Replace(recipientName)
	b.WriteString("[@" + name + "](mention://member/" + recipientID + ") Decision: " + question)
	if len(options) > 0 {
		b.WriteString("\n")
		for i, o := range options {
			b.WriteString("\n" + strconv.Itoa(i+1) + ". " + o)
			if pick != nil && *pick == i+1 {
				b.WriteString(" (my pick)")
			}
		}
	}
	return b.String()
}

// AskIssueDecision posts the question as a comment that mentions the
// recipient and records the decision with it, in one transaction.
func (h *Handler) AskIssueDecision(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	var req AskIssueDecisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Question = strings.TrimSpace(sanitizeNullBytes(req.Question))
	if req.Question == "" || !singleLine(req.Question) || utf8.RuneCountInString(req.Question) > maxDecisionQuestion {
		writeError(w, http.StatusBadRequest, "question must be one line of 1 to 300 characters")
		return
	}
	if len(req.Options) > maxDecisionOptions {
		writeError(w, http.StatusBadRequest, "at most 2 options")
		return
	}
	options := make([]string, len(req.Options))
	for i, o := range req.Options {
		o = strings.TrimSpace(sanitizeNullBytes(o))
		if o == "" || !singleLine(o) || utf8.RuneCountInString(o) > maxDecisionOptionLen {
			writeError(w, http.StatusBadRequest, "each option must be one line of 1 to 200 characters")
			return
		}
		if !inertLabel(o) {
			writeError(w, http.StatusBadRequest, "options are plain text: no links, mentions, brackets or leading /")
			return
		}
		options[i] = o
	}
	var pick pgtype.Int2
	if req.Pick != nil {
		if *req.Pick < 1 || *req.Pick > len(options) {
			writeError(w, http.StatusBadRequest, "pick must be the number of one of the options")
			return
		}
		pick = pgtype.Int2{Int16: int16(*req.Pick), Valid: true}
	}
	recipientID, ok := parseUUIDOrBadRequest(w, req.RecipientID, "recipient_id")
	if !ok {
		return
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: recipientID, WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "recipient_id is not a member of this workspace")
		return
	}
	// A guest sees only the projects shared with them and has no route to the
	// decision endpoints, so they could never answer. A private project the
	// recipient is not in fails at delivery, below.
	if member.Role == "guest" {
		writeError(w, http.StatusBadRequest, "a guest cannot be asked a decision")
		return
	}
	recipient, err := h.Queries.GetUser(r.Context(), recipientID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "recipient_id is not a member of this workspace")
		return
	}
	askerType, askerID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	if askerType == "member" && askerID == uuidToString(recipientID) {
		writeError(w, http.StatusBadRequest, "you cannot ask yourself a decision")
		return
	}

	content := decisionComment(uuidToString(recipientID), recipient.Name, req.Question, options, req.Pick)
	var decision db.IssueDecision
	var announce inbox.Deferred
	hook := func(ctx context.Context, q *db.Queries, c db.Comment) error {
		var err error
		decision, err = q.CreateIssueDecision(ctx, db.CreateIssueDecisionParams{
			ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentID: c.ID,
			AskerType: askerType, AskerID: parseUUID(askerID), RecipientID: recipientID,
			Question: req.Question, Options: options, Pick: pick,
		})
		if err != nil {
			return err
		}
		// The recipient's request is written here, with the decision, so an ask
		// that succeeds always leaves one open row: a muted mention does not
		// drop it, and a recipient who cannot see the issue fails the ask. The
		// mention fanout skips them (DecisionRecipientPayloadKey).
		details, _ := json.Marshal(map[string]string{"comment_id": uuidToString(c.ID), "mention_via": inbox.MentionViaMember})
		_, inserted, err := inbox.Deliver(ctx, q, &announce, inbox.Notification{
			Params: db.CreateInboxItemParams{
				ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, RecipientType: "member", RecipientID: recipientID,
				Type: "mentioned", Severity: "info", IssueID: issue.ID, Title: issue.Title,
				Body:      pgtype.Text{String: content, Valid: true},
				ActorType: pgtype.Text{String: askerType, Valid: true}, ActorID: parseUUID(askerID),
				Details: details,
			},
			IssueStatus:       &issue.Status,
			IgnorePreferences: true,
		})
		if err != nil {
			return err
		}
		if !inserted {
			return &decisionRefusal{status: http.StatusBadRequest, msg: "recipient_id cannot see this issue"}
		}
		return nil
	}
	commentID, ok := h.postDecisionComment(w, r, CreateCommentRequest{Content: content, ParentID: req.ParentID}, hook, uuidToString(recipientID))
	if !ok {
		return
	}
	announce.Flush(h.Bus)
	if !decision.ID.Valid {
		// An Idempotency-Key replay: the hook did not run this time.
		decision, err = h.Queries.GetIssueDecisionByComment(r.Context(), db.GetIssueDecisionByCommentParams{
			WorkspaceID: issue.WorkspaceID, CommentID: parseUUID(commentID), RecipientID: recipientID,
		})
		if err != nil {
			writeError(w, http.StatusConflict, "this Idempotency-Key was used for another comment")
			return
		}
	}
	writeJSON(w, http.StatusCreated, decisionToResponse(decision))
}

// ListIssueDecisions lists the issue's decisions, oldest first. ?state=open
// lists only those still waiting, so an agent can check before it asks again.
func (h *Handler) ListIssueDecisions(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	state := r.URL.Query().Get("state")
	switch state {
	case "", "open", "answered", "declined", "withdrawn":
	default:
		writeError(w, http.StatusBadRequest, "state must be open, answered, declined or withdrawn")
		return
	}
	rows, err := h.Queries.ListIssueDecisions(r.Context(), db.ListIssueDecisionsParams{
		WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, State: state,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list decisions")
		return
	}
	out := make([]IssueDecisionResponse, len(rows))
	for i, d := range rows {
		out[i] = decisionToResponse(d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": out})
}

// loadDecision loads the {decisionId} decision on the {id} issue.
func (h *Handler) loadDecision(w http.ResponseWriter, r *http.Request) (db.Issue, db.IssueDecision, bool) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return db.Issue{}, db.IssueDecision{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "decisionId"), "decision id")
	if !ok {
		return db.Issue{}, db.IssueDecision{}, false
	}
	d, err := h.Queries.GetIssueDecision(r.Context(), db.GetIssueDecisionParams{ID: id, WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		writeError(w, http.StatusNotFound, "decision not found")
		return db.Issue{}, db.IssueDecision{}, false
	}
	return issue, d, true
}

// recipientOf checks that the caller is the decision's recipient, acting as
// themselves, and that the decision still waits.
func (h *Handler) recipientOf(w http.ResponseWriter, r *http.Request, issue db.Issue, d db.IssueDecision) bool {
	userID, ok := requireUserID(w, r)
	if !ok {
		return false
	}
	// A machine credential (a task token, or a cloud PAT that resolves to its
	// owner as a member) never answers for a human.
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "only the member asked can answer this decision")
		return false
	}
	actorType, actorID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	if actorType != "member" || actorID != uuidToString(d.RecipientID) {
		writeError(w, http.StatusForbidden, "only the member asked can answer this decision")
		return false
	}
	if d.State != "open" {
		writeError(w, http.StatusConflict, "the decision is no longer open")
		return false
	}
	return true
}

type AnswerIssueDecisionRequest struct {
	// Option is the 1-based index of the chosen option.
	Option *int `json:"option"`
	// Text is a free answer, or a note after the chosen option.
	Text string `json:"text"`
}

// AnswerIssueDecision posts the recipient's answer as a reply in the
// decision's thread and records it, with the decision's inbox request, in the
// comment's transaction. The reply is a normal comment, so it wakes the agent
// that asked.
func (h *Handler) AnswerIssueDecision(w http.ResponseWriter, r *http.Request) {
	issue, d, ok := h.loadDecision(w, r)
	if !ok || !h.recipientOf(w, r, issue, d) {
		return
	}
	var req AnswerIssueDecisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	text := strings.TrimSpace(sanitizeNullBytes(req.Text))
	var option pgtype.Int2
	content := text
	if req.Option != nil {
		if *req.Option < 1 || *req.Option > len(d.Options) {
			writeError(w, http.StatusBadRequest, "option must be the number of one of the options")
			return
		}
		option = pgtype.Int2{Int16: int16(*req.Option), Valid: true}
		// Plain text: it is also the "Answered: …" line of the inbox row.
		content = d.Options[*req.Option-1]
		if text != "" {
			content += "\n\n" + text
		}
	}
	if content == "" {
		writeError(w, http.StatusBadRequest, "choose an option or write an answer")
		return
	}

	parentID := uuidToString(d.CommentID)
	comment := CreateCommentRequest{Content: content, ParentID: &parentID}
	item, err := h.Queries.GetOpenInboxRequestForComment(r.Context(), db.GetOpenInboxRequestForCommentParams{
		WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, CommentID: parentID,
	})
	switch {
	case err == nil:
		itemID := uuidToString(item.ID)
		comment.InboxRequestID = &itemID
	case !errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusInternalServerError, "failed to answer decision")
		return
	}
	hook := func(ctx context.Context, q *db.Queries, _ db.Comment) error {
		_, err := q.AnswerIssueDecision(ctx, db.AnswerIssueDecisionParams{
			ID: d.ID, WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID,
			AnswerOption: option, Answer: inbox.AnswerText(content),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errInboxRequestNotOpen
		}
		return err
	}
	if _, ok := h.postDecisionComment(w, r, comment, hook); !ok {
		return
	}
	h.writeDecision(w, r, d, http.StatusOK)
}

// DeclineIssueDecision is "Close without answer" for a decision: it closes
// the decision's inbox request the same way, with the note in its thread.
func (h *Handler) DeclineIssueDecision(w http.ResponseWriter, r *http.Request) {
	issue, d, ok := h.loadDecision(w, r)
	if !ok || !h.recipientOf(w, r, issue, d) {
		return
	}
	item, err := h.Queries.GetOpenInboxRequestForComment(r.Context(), db.GetOpenInboxRequestForCommentParams{
		WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, CommentID: uuidToString(d.CommentID),
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to decline decision")
		return
	}
	if err == nil {
		if _, ok := h.closeInboxRequestItem(w, r, item); !ok {
			return
		}
		h.writeDecision(w, r, d, http.StatusOK)
		return
	}
	// No open request carries it (the recipient turned mention notifications
	// off): decline the decision alone and leave the same note.
	parentID := uuidToString(d.CommentID)
	if _, ok := h.postDecisionComment(w, r, CreateCommentRequest{Content: closedWithoutAnswerNote, ParentID: &parentID},
		func(ctx context.Context, q *db.Queries, _ db.Comment) error {
			rows, err := q.DeclineIssueDecisionsForComment(ctx, db.DeclineIssueDecisionsForCommentParams{
				WorkspaceID: d.WorkspaceID, CommentID: d.CommentID, RecipientID: d.RecipientID,
			})
			if err == nil && len(rows) == 0 {
				return errInboxRequestNotOpen
			}
			return err
		}); !ok {
		return
	}
	h.writeDecision(w, r, d, http.StatusOK)
}

// WithdrawIssueDecision lets the asker take an open question back. It closes
// the recipient's inbox request for it; no note is posted.
func (h *Handler) WithdrawIssueDecision(w http.ResponseWriter, r *http.Request) {
	issue, d, ok := h.loadDecision(w, r)
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	if actorType != d.AskerType || actorID != uuidToString(d.AskerID) {
		writeError(w, http.StatusForbidden, "only the asker can withdraw this decision")
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to withdraw decision")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	withdrawn, err := qtx.WithdrawIssueDecision(r.Context(), db.WithdrawIssueDecisionParams{
		ID: d.ID, WorkspaceID: d.WorkspaceID, AskerType: d.AskerType, AskerID: d.AskerID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "the decision is no longer open")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to withdraw decision")
		return
	}
	closed, err := qtx.CloseInboxRequestsForComment(r.Context(), db.CloseInboxRequestsForCommentParams{
		WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, CommentID: uuidToString(d.CommentID),
	})
	if err != nil || tx.Commit(r.Context()) != nil {
		writeError(w, http.StatusInternalServerError, "failed to withdraw decision")
		return
	}
	for _, row := range closed {
		h.publish(protocol.EventInboxRequestChanged, uuidToString(d.WorkspaceID), actorType, actorID, map[string]any{
			"recipient_id": uuidToString(row.RecipientID),
			"item_id":      uuidToString(row.ID),
		})
	}
	writeJSON(w, http.StatusOK, decisionToResponse(withdrawn))
}

func (h *Handler) writeDecision(w http.ResponseWriter, r *http.Request, d db.IssueDecision, status int) {
	fresh, err := h.Queries.GetIssueDecision(r.Context(), db.GetIssueDecisionParams{ID: d.ID, WorkspaceID: d.WorkspaceID, IssueID: d.IssueID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read decision")
		return
	}
	writeJSON(w, status, decisionToResponse(fresh))
}

// withdrawDeletedDecisions runs in the transaction that deletes commentID: an
// open decision it asked loses its question, so it is withdrawn and its
// recipient's request closed, rather than left open with no comment to reply
// under.
func withdrawDeletedDecisions(ctx context.Context, q *db.Queries, commentID, workspaceID pgtype.UUID) ([]db.CloseInboxRequestsForCommentRow, error) {
	withdrawn, err := q.WithdrawIssueDecisionsForComment(ctx, db.WithdrawIssueDecisionsForCommentParams{
		WorkspaceID: workspaceID, CommentID: commentID,
	})
	if err != nil {
		return nil, err
	}
	var closed []db.CloseInboxRequestsForCommentRow
	for _, d := range withdrawn {
		rows, err := q.CloseInboxRequestsForComment(ctx, db.CloseInboxRequestsForCommentParams{
			WorkspaceID: workspaceID, RecipientID: d.RecipientID, CommentID: uuidToString(commentID),
		})
		if err != nil {
			return nil, err
		}
		closed = append(closed, rows...)
	}
	return closed, nil
}
