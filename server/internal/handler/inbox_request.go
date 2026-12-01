package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// InboxAnswersPayloadKey is true on the comment:created event of a comment a
// member typed in person through CreateComment, the only comment that answers
// their open requests on the issue. A machine credential that resolves to the
// member, an agent, a decision action's comment (an option, a close note, a
// question) and the "Close without answer" note leave it out, so they answer
// nothing; so does any event that does not carry it.
const InboxAnswersPayloadKey = "inbox_answers"

// closedWithoutAnswerNote is the reply "Close without answer" leaves in a
// mention's thread, so whoever asked knows no answer is coming.
const closedWithoutAnswerNote = "Closed without an answer."

// CloseInboxRequest is "Close without answer" on one of the caller's open
// requests. On a mention made in a comment it also posts a short note in that
// comment's thread. The request closes first, so the note does not count as
// the answer.
func (h *Handler) CloseInboxRequest(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.loadInboxItemForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	item, ok := h.closeInboxRequestItem(w, r, prev)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.enrichInboxResponse(r.Context(), inboxToResponse(item), item.IssueID))
}

// closeInboxRequestItem closes one of the caller's open requests without an
// answer, declines the decision its comment asks, if any, and leaves the
// close note. It writes the error response itself when it fails.
func (h *Handler) closeInboxRequestItem(w http.ResponseWriter, r *http.Request, prev db.InboxItem) (db.InboxItem, bool) {
	userID := requestUserID(r)
	_, isDecision, err := decisionOfRequest(r.Context(), h.Queries, prev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return db.InboxItem{}, false
	}
	if isDecision && isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "only the member asked can close this decision")
		return db.InboxItem{}, false
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return db.InboxItem{}, false
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	// Issue, then decision, then request: the order a reply takes (CreateComment
	// updates the issue first), so a reply and a close in two tabs queue
	// instead of deadlocking.
	if prev.IssueID.Valid {
		if _, err := qtx.LockIssueForWrite(r.Context(), db.LockIssueForWriteParams{ID: prev.IssueID, WorkspaceID: prev.WorkspaceID}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to close request")
			return db.InboxItem{}, false
		}
	}
	if err := lockDecisionOfRequest(r.Context(), qtx, prev); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return db.InboxItem{}, false
	}

	item, err := qtx.CloseInboxRequest(r.Context(), db.CloseInboxRequestParams{
		ID: prev.ID, WorkspaceID: prev.WorkspaceID, RecipientID: parseUUID(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "not an open request")
		return db.InboxItem{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return db.InboxItem{}, false
	}

	var note *db.Comment
	if parent, ok := h.requestComment(r, qtx, item); ok {
		if _, err := qtx.DeclineIssueDecisionsForComment(r.Context(), db.DeclineIssueDecisionsForCommentParams{
			WorkspaceID: item.WorkspaceID, CommentID: parent.ID, RecipientID: item.RecipientID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to close request")
			return db.InboxItem{}, false
		}
		created, err := qtx.CreateComment(r.Context(), db.CreateCommentParams{
			ID:          dbid.NewV7(),
			IssueID:     parent.IssueID,
			WorkspaceID: parent.WorkspaceID,
			AuthorType:  "member",
			AuthorID:    parseUUID(userID),
			Content:     closedWithoutAnswerNote,
			Type:        "comment",
			ParentID:    parent.ID,
		})
		if err != nil {
			slog.Warn("close request: note failed", append(logger.RequestAttrs(r), "error", err, "item_id", uuidToString(item.ID))...)
			writeError(w, http.StatusInternalServerError, "failed to close request")
			return db.InboxItem{}, false
		}
		c := created.Comment()
		note = &c
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to close request")
		return db.InboxItem{}, false
	}

	workspaceID := uuidToString(item.WorkspaceID)
	if note != nil {
		payload := map[string]any{"comment": commentToResponse(*note, nil, nil)}
		if issue, err := h.Queries.GetIssue(r.Context(), note.IssueID); err == nil {
			payload["issue_title"] = issue.Title
			payload["issue_status"] = issue.Status
			payload["issue_assignee_type"] = textToPtr(issue.AssigneeType)
			payload["issue_assignee_id"] = uuidToPtr(issue.AssigneeID)
		}
		h.publish(protocol.EventCommentCreated, workspaceID, "member", userID, payload)
	}
	h.publish(protocol.EventInboxRequestChanged, workspaceID, "member", userID, map[string]any{
		"recipient_id": userID,
		"item_id":      uuidToString(item.ID),
	})
	return item, true
}

// AnswerInboxRequestElsewhereRequest records where the recipient answered.
type AnswerInboxRequestElsewhereRequest struct {
	// Answer quotes the answer or links to it, for example the chat message.
	Answer string `json:"answer"`
}

// AnswerInboxRequestElsewhere marks one of the caller's open mention requests
// answered when the answer was given outside Multica (a chat, a mail). An
// agent may call it only in a run its owner triggered (requireInboxOwnerAccess),
// which is where an answer given in chat arrives. A structured decision is
// answered in free text with the same answer.
func (h *Handler) AnswerInboxRequestElsewhere(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.loadInboxItemForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var req AnswerInboxRequestElsewhereRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	answer := inbox.AnswerText(req.Answer)
	if answer == "" {
		writeError(w, http.StatusBadRequest, "answer is required: quote the answer or link to it")
		return
	}
	userID := requestUserID(r)
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer request")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	// Issue, then decision, then request: the order every request write takes.
	if prev.IssueID.Valid {
		if _, err := qtx.LockIssueForWrite(r.Context(), db.LockIssueForWriteParams{ID: prev.IssueID, WorkspaceID: prev.WorkspaceID}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to answer request")
			return
		}
	}
	if err := lockDecisionOfRequest(r.Context(), qtx, prev); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer request")
		return
	}
	item, err := qtx.AnswerInboxRequestElsewhere(r.Context(), db.AnswerInboxRequestElsewhereParams{
		ID: prev.ID, WorkspaceID: prev.WorkspaceID, RecipientID: parseUUID(userID), Answer: answer,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "not an open request")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer request")
		return
	}
	if d, isDecision, err := decisionOfRequest(r.Context(), qtx, item); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer request")
		return
	} else if isDecision && d.State == "open" {
		if _, err := qtx.AnswerIssueDecision(r.Context(), db.AnswerIssueDecisionParams{
			ID: d.ID, WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, Answer: answer,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to answer request")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer request")
		return
	}
	logAgentInboxWrite(r, "answer_elsewhere", "item_id", uuidToString(item.ID))
	h.publish(protocol.EventInboxRequestChanged, uuidToString(item.WorkspaceID), "member", userID, map[string]any{
		"recipient_id": userID,
		"item_id":      uuidToString(item.ID),
	})
	writeJSON(w, http.StatusOK, h.enrichInboxResponse(r.Context(), inboxToResponse(item), item.IssueID))
}

// AnswerIssueInboxRequestsElsewhere records an answer the caller gave outside
// Multica to every open question on one issue, in one transaction: each open
// mention request of theirs there, snoozed ones included, and each open
// decision asked of them there, in free text. 409 when none is open.
func (h *Handler) AnswerIssueInboxRequestsElsewhere(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok || !h.requireInboxOwnerAccess(w, r, userID, wsUUID) {
		return
	}
	issueID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "issueId"), "issue id")
	if !ok {
		return
	}
	// An issue in a private project the caller cannot see (never granted, or
	// revoked since their questions arrived) answers like a missing one, as
	// for a single request (loadInboxItemForUser).
	if !h.requireIssueIDVisible(w, r, workspaceID, issueID, http.StatusNotFound, "issue not found") {
		return
	}
	var req AnswerInboxRequestElsewhereRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	answer := inbox.AnswerText(req.Answer)
	if answer == "" {
		writeError(w, http.StatusBadRequest, "answer is required: quote the answer or link to it")
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer requests")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	// Issue, then decision, then request: the order every request write takes.
	if _, err := qtx.LockIssueForWrite(r.Context(), db.LockIssueForWriteParams{ID: issueID, WorkspaceID: wsUUID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "issue not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to answer requests")
		}
		return
	}
	decisions, err := qtx.LockOpenIssueDecisionsForRecipient(r.Context(), db.LockOpenIssueDecisionsForRecipientParams{
		WorkspaceID: wsUUID, IssueID: issueID, RecipientID: parseUUID(userID),
		AskedBefore: pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer requests")
		return
	}
	for _, d := range decisions {
		if _, err := qtx.AnswerIssueDecision(r.Context(), db.AnswerIssueDecisionParams{
			ID: d.ID, WorkspaceID: d.WorkspaceID, RecipientID: d.RecipientID, Answer: answer,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to answer requests")
			return
		}
	}
	ids, err := qtx.AnswerOpenInboxRequestsOnIssue(r.Context(), db.AnswerOpenInboxRequestsOnIssueParams{
		WorkspaceID: wsUUID, IssueID: issueID, RecipientID: parseUUID(userID), Answer: answer,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer requests")
		return
	}
	if len(ids) == 0 {
		writeError(w, http.StatusConflict, "no open request on the issue")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to answer requests")
		return
	}
	logAgentInboxWrite(r, "answer_elsewhere", "issue_id", uuidToString(issueID))
	for _, id := range ids {
		h.publish(protocol.EventInboxRequestChanged, uuidToString(wsUUID), "member", userID, map[string]any{
			"recipient_id": userID,
			"item_id":      uuidToString(id),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"issue_id": uuidToString(issueID), "count": len(ids)})
}

// inboxRequestForReply checks that a comment about to be posted may answer the
// caller's open mention request: the request is the author's own, on this
// issue, and a mention made in a comment is answered in that comment's
// thread. A mention in the issue description has no thread.
func (h *Handler) inboxRequestForReply(w http.ResponseWriter, r *http.Request, issue db.Issue, parentID pgtype.UUID, authorType, authorID, requestID string) (db.InboxItem, bool) {
	id, ok := parseUUIDOrBadRequest(w, requestID, "inbox_request_id")
	if !ok {
		return db.InboxItem{}, false
	}
	item, err := h.Queries.GetInboxItemInWorkspace(r.Context(), db.GetInboxItemInWorkspaceParams{ID: id, WorkspaceID: issue.WorkspaceID})
	if err != nil || authorType != "member" || item.RecipientType != "member" || uuidToString(item.RecipientID) != authorID ||
		item.IssueID != issue.ID || item.Type != "mentioned" {
		writeError(w, http.StatusBadRequest, "inbox_request_id is not your mention on this issue")
		return db.InboxItem{}, false
	}
	if !inbox.IsOpenRequest(item) {
		writeError(w, http.StatusConflict, "the request is no longer open")
		return db.InboxItem{}, false
	}
	// A structured decision is answered by its recipient in person, under its
	// own question, so the answer and the decision commit together.
	d, isDecision, err := decisionOfRequest(r.Context(), h.Queries, item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read the request")
		return db.InboxItem{}, false
	}
	if isDecision {
		if isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, "only the member asked can answer this decision")
			return db.InboxItem{}, false
		}
		if parentID != d.CommentID {
			writeError(w, http.StatusBadRequest, "a reply to this decision goes under its question")
			return db.InboxItem{}, false
		}
	}
	if question, ok := h.requestComment(r, h.Queries, item); ok {
		if !parentID.Valid || !h.sameThread(r, issue.WorkspaceID, parentID, question.ID) {
			writeError(w, http.StatusBadRequest, "a reply to this request goes in its thread")
			return db.InboxItem{}, false
		}
	}
	return item, true
}

// sameThread reports whether two comments sit in the same thread.
func (h *Handler) sameThread(r *http.Request, workspaceID, a, b pgtype.UUID) bool {
	rootA, errA := h.Queries.GetThreadRoot(r.Context(), db.GetThreadRootParams{CommentID: a, WorkspaceID: workspaceID})
	rootB, errB := h.Queries.GetThreadRoot(r.Context(), db.GetThreadRootParams{CommentID: b, WorkspaceID: workspaceID})
	return errA == nil && errB == nil && rootA.ID == rootB.ID
}

// errInboxRequestNotOpen rolls back a reply whose request was answered or
// closed between the check and the write, so the reply is not posted as an
// answer to a request that no longer waits for one.
var errInboxRequestNotOpen = errors.New("inbox request no longer open")

// beforeInboxReplyAnswer runs inside the comment's transaction just before its
// answer is written. Tests use it to change the request in between.
var beforeInboxReplyAnswer func()

// answerInboxRequestWith records content as the request's answer inside the
// comment's transaction, or fails it with errInboxRequestNotOpen. A retry with
// the same Idempotency-Key is served the committed comment before this runs.
func answerInboxRequestWith(ctx context.Context, q *db.Queries, item *db.InboxItem, content string) error {
	if item == nil {
		return nil
	}
	if beforeInboxReplyAnswer != nil {
		beforeInboxReplyAnswer()
	}
	_, err := q.AnswerInboxRequest(ctx, db.AnswerInboxRequestParams{
		ID: item.ID, WorkspaceID: item.WorkspaceID, RecipientID: item.RecipientID, Answer: inbox.AnswerText(content),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errInboxRequestNotOpen
	}
	return err
}

// InboxRequestsPage is one page of the caller's open requests.
type InboxRequestsPage struct {
	Items []InboxItemResponse `json:"items"`
	// NextCursor reads the next page; null on the last one.
	NextCursor *string `json:"next_cursor"`
}

// ListInboxRequests pages the caller's open requests, newest first. The live
// list (GET /api/inbox?requests=paged) carries only updates; a client reads
// every page here, so no number of requests puts one out of reach.
func (h *Handler) ListInboxRequests(w http.ResponseWriter, r *http.Request) {
	r, cancel := h.inboxReadRequest(r)
	defer cancel()
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok || !h.requireInboxOwnerAccess(w, r, userID, wsUUID) {
		return
	}
	hidden, ok := h.requestInboxHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	params := db.ListOpenInboxRequestsPageParams{
		WorkspaceID: wsUUID, RecipientID: parseUUID(userID), HiddenProjectIds: hidden.Param(), PageSize: inbox.OpenRequestPageSize,
	}
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		at, id, found := strings.Cut(cursor, "_")
		created, errAt := time.Parse(time.RFC3339Nano, at)
		var before pgtype.UUID
		if !found || errAt != nil || before.Scan(id) != nil {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		params.BeforeCreatedAt = pgtype.Timestamptz{Time: created, Valid: true}
		params.BeforeID = before
	}
	rows, err := runInboxRead(r.Context(), h, "list_requests", func(ctx context.Context, q *db.Queries) ([]db.ListOpenInboxRequestsPageRow, error) {
		return q.ListOpenInboxRequestsPage(ctx, params)
	})
	if err != nil {
		writeInboxReadError(w, err, "failed to list requests")
		return
	}
	issuePrefix := h.getIssuePrefix(r.Context(), wsUUID)
	page := InboxRequestsPage{Items: make([]InboxItemResponse, len(rows))}
	for i, row := range rows {
		page.Items[i] = inboxRowToResponse(db.ListInboxItemsRow(row), issuePrefix)
	}
	if len(rows) == int(inbox.OpenRequestPageSize) {
		last := rows[len(rows)-1]
		next := last.CreatedAt.Time.UTC().Format(time.RFC3339Nano) + "_" + uuidToString(last.ID)
		page.NextCursor = &next
	}
	writeJSON(w, http.StatusOK, page)
}

// openRequestCount is how many open requests a bulk archive left in the
// caller's inbox. A failed count reports none: the archive itself succeeded.
// Rows in projects the caller cannot see are not counted, as the list leaves
// them out.
func (h *Handler) openRequestCount(r *http.Request, workspaceID pgtype.UUID, userID string) int64 {
	hidden, err := h.hiddenProjects(r, uuidToString(workspaceID))
	if err != nil {
		slog.Warn("inbox: resolve project access for the open request count failed", "error", err)
		return 0
	}
	n, err := h.Queries.CountOpenInboxRequests(r.Context(), db.CountOpenInboxRequestsParams{
		WorkspaceID: workspaceID, RecipientID: parseUUID(userID), HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		slog.Warn("inbox: count open requests failed", "error", err)
		return 0
	}
	return n
}

// requestComment is the comment a mention request was raised in, when it
// still exists on the request's issue.
func (h *Handler) requestComment(r *http.Request, q *db.Queries, item db.InboxItem) (db.Comment, bool) {
	if item.Type != "mentioned" || !item.IssueID.Valid {
		return db.Comment{}, false
	}
	var d struct {
		CommentID string `json:"comment_id"`
	}
	if json.Unmarshal(item.Details, &d) != nil || d.CommentID == "" {
		return db.Comment{}, false
	}
	var id pgtype.UUID
	if id.Scan(d.CommentID) != nil {
		return db.Comment{}, false
	}
	c, err := q.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{ID: id, WorkspaceID: item.WorkspaceID})
	if err != nil || c.IssueID != item.IssueID {
		return db.Comment{}, false
	}
	return c, true
}
