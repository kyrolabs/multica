package handler

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// decisionFixture: asker (a second member) asks the test user on an issue.
type decisionFixture struct {
	requestFixture
	askerID string
}

func newDecisionFixture(t *testing.T) decisionFixture {
	t.Helper()
	f := newRequestFixture(t)
	askerID := dbfx.User(t, "Asker", "decision-asker-"+uuid.NewString()+"@multica.ai")
	dbfx.Member(t, f.workspaceID, askerID, "member")
	dbfx.Cleanup(t, `DELETE FROM issue_decision WHERE workspace_id = $1`, f.workspaceID)
	return decisionFixture{requestFixture: f, askerID: askerID}
}

func (f decisionFixture) call(t *testing.T, h http.HandlerFunc, userID, path string, body any, params ...string) *testutil.Response {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, path, body), "X-User-ID", userID, "X-Workspace-ID", f.workspaceID)
	return testutil.Call(t, h, withURLParams(req, append([]string{"id", f.issueID}, params...)...))
}

func (f decisionFixture) ask(t *testing.T, body map[string]any) (*testutil.Response, IssueDecisionResponse) {
	t.Helper()
	if _, ok := body["recipient_id"]; !ok {
		body["recipient_id"] = testUserID
	}
	resp := f.call(t, testHandler.AskIssueDecision, f.askerID, "/api/issues/"+f.issueID+"/decisions", body)
	var d IssueDecisionResponse
	if resp.Code == http.StatusCreated {
		resp.JSON(&d)
	}
	return resp, d
}

// mentionRow is the recipient's request the ask delivered with the decision:
// exactly one row for its comment.
func (f decisionFixture) mentionRow(t *testing.T, d IssueDecisionResponse) string {
	t.Helper()
	var ids []string
	rows, err := testPool.Query(context.Background(), `SELECT id FROM inbox_item
		WHERE recipient_id = $1 AND type = 'mentioned' AND details->>'comment_id' = $2`, testUserID, d.CommentID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 {
		t.Fatalf("rows delivered for the decision = %d, want 1", len(ids))
	}
	if state := requestState(t, ids[0]); state != "open" {
		t.Fatalf("delivered request_state = %q, want open", state)
	}
	return ids[0]
}

func (f decisionFixture) act(t *testing.T, action, userID string, d IssueDecisionResponse, body any) *testutil.Response {
	t.Helper()
	h := map[string]http.HandlerFunc{
		"answer": testHandler.AnswerIssueDecision, "decline": testHandler.DeclineIssueDecision, "withdraw": testHandler.WithdrawIssueDecision,
	}[action]
	return f.call(t, h, userID, "/api/issues/"+f.issueID+"/decisions/"+d.ID+"/"+action, body, "decisionId", d.ID)
}

func decisionState(t *testing.T, id string) (state string, option *int) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `SELECT state, answer_option FROM issue_decision WHERE id = $1`, id).Scan(&state, &option); err != nil {
		t.Fatal(err)
	}
	return state, option
}

func TestAskIssueDecisionPostsTheQuestionAndRecordsIt(t *testing.T) {
	f := newDecisionFixture(t)
	// The question's comment:created event names the recipient, so the
	// mention fanout skips them without a lookup of its own.
	var mu sync.Mutex
	announced := map[string]string{}
	testHandler.Bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		c, ok := payload["comment"].(CommentResponse)
		if !ok || c.IssueID != f.issueID {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		announced[c.ID], _ = payload[DecisionRecipientPayloadKey].(string)
	})
	resp, d := f.ask(t, map[string]any{"question": "Ship the text?", "options": []string{"Ship it", "Rewrite"}, "pick": 1})
	resp.Want(http.StatusCreated)
	var plain CommentResponse
	f.reply(t, f.askerID, map[string]any{"content": "an ordinary comment"}).Want(http.StatusCreated).JSON(&plain)
	mu.Lock()
	if announced[d.CommentID] != testUserID || announced[plain.ID] != "" {
		t.Fatalf("decision recipient on events: question=%q ordinary=%q", announced[d.CommentID], announced[plain.ID])
	}
	mu.Unlock()
	if d.State != "open" || len(d.Options) != 2 || d.Pick == nil || *d.Pick != 1 || d.AskerID != f.askerID || d.RecipientID != testUserID {
		t.Fatalf("decision = %+v", d)
	}
	var content, author string
	if err := testPool.QueryRow(context.Background(), `SELECT content, author_id FROM comment WHERE id = $1`, d.CommentID).Scan(&content, &author); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mention://member/" + testUserID, "Ship the text?", "Decision: Ship the text?", "1. Ship it (my pick)", "2. Rewrite"} {
		if !strings.Contains(content, want) {
			t.Fatalf("comment %q lacks %q", content, want)
		}
	}
	if author != f.askerID {
		t.Fatalf("comment author = %s, want the asker", author)
	}

	var list struct {
		Decisions []IssueDecisionResponse `json:"decisions"`
	}
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/issues/"+f.issueID+"/decisions?state=open", nil),
		"X-User-ID", f.askerID, "X-Workspace-ID", f.workspaceID)
	testutil.Call(t, testHandler.ListIssueDecisions, withURLParam(req, "id", f.issueID)).Want(http.StatusOK).JSON(&list)
	if len(list.Decisions) != 1 || list.Decisions[0].ID != d.ID {
		t.Fatalf("open decisions = %+v", list.Decisions)
	}

	for name, body := range map[string]map[string]any{
		"three options":     {"question": "q", "options": []string{"a", "b", "c"}},
		"two lines":         {"question": "q\nmore"},
		"pick out of range": {"question": "q", "options": []string{"a"}, "pick": 2},
		"not a member":      {"question": "q", "recipient_id": uuid.NewString()},
	} {
		if resp, _ := f.ask(t, body); resp.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, resp.Code)
		}
	}
}

// A decision's request is a mention row: every archive path leaves it open.
func TestArchiveLockKeepsDecisionRequests(t *testing.T) {
	call := func(f decisionFixture, h http.HandlerFunc, path string, id string) *testutil.Response {
		req := inboxRequest(http.MethodPost, path, f.workspaceID)
		if id != "" {
			req = withURLParam(req, "id", id)
		}
		return testutil.Call(t, inboxWorkspaceHandler(h), req)
	}
	for _, tc := range []struct {
		name    string
		prepare func(f decisionFixture)
		archive func(f decisionFixture, rowID string) *testutil.Response
	}{
		{name: "single archive", archive: func(f decisionFixture, rowID string) *testutil.Response {
			return call(f, testHandler.ArchiveInboxItem, "/api/inbox/"+rowID+"/archive", rowID)
		}},
		{name: "archive all", archive: func(f decisionFixture, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveAllInbox, "/api/inbox/archive-all", "")
		}},
		{name: "archive all read", archive: func(f decisionFixture, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveAllReadInbox, "/api/inbox/archive-all-read", "")
		}},
		{name: "archive completed", prepare: func(f decisionFixture) {
			dbfx.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, f.issueID)
		}, archive: func(f decisionFixture, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveCompletedInbox, "/api/inbox/archive-completed", "")
		}},
		{name: "automatic archive", archive: func(f decisionFixture, _ string) *testutil.Response {
			if _, err := testHandler.Queries.ArchiveInboxByIssue(context.Background(), dbArchiveByIssue(f.workspaceID, f.issueID)); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
		{name: "trim", archive: func(f decisionFixture, rowID string) *testutil.Response {
			dbfx.Exec(t, `UPDATE inbox_item SET created_at = now() - interval '1 day' WHERE id = $1`, rowID)
			f.row(t, "new_comment", "", true, "")
			if _, err := testHandler.Queries.ArchiveInboxOverflow(context.Background(), dbArchiveOverflow(f.workspaceID)); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDecisionFixture(t)
			if tc.prepare != nil {
				tc.prepare(f)
			}
			resp, d := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"A", "B"}})
			resp.Want(http.StatusCreated)
			rowID := f.mentionRow(t, d)
			// Read, so "archive all read" would take it if it were not locked.
			dbfx.Exec(t, `UPDATE inbox_item SET read = true WHERE id = $1`, rowID)
			if r := tc.archive(f, rowID); r != nil {
				r.Want(http.StatusOK)
			}
			if archived(t, rowID) {
				t.Fatal("the decision's open request was archived")
			}
			if state, _ := decisionState(t, d.ID); state != "open" {
				t.Fatalf("decision state = %q, want open", state)
			}
		})
	}
}

func TestAnswerIssueDecisionByOption(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"Ship it", "Rewrite"}, "pick": 1})
	rowID := f.mentionRow(t, d)

	f.act(t, "answer", f.askerID, d, map[string]any{"option": 2}).Want(http.StatusForbidden)
	f.act(t, "answer", testUserID, d, map[string]any{"option": 3}).Want(http.StatusBadRequest)

	var got IssueDecisionResponse
	f.act(t, "answer", testUserID, d, map[string]any{"option": 2}).Want(http.StatusOK).JSON(&got)
	if got.State != "answered" || got.AnswerOption == nil || *got.AnswerOption != 2 {
		t.Fatalf("answered decision = %+v", got)
	}
	if state := requestState(t, rowID); state != "answered" {
		t.Fatalf("request_state = %q, want answered", state)
	}
	var replies int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM comment WHERE parent_id = $1 AND author_id = $2 AND content = 'Rewrite'`, d.CommentID, testUserID).Scan(&replies); err != nil {
		t.Fatal(err)
	}
	if replies != 1 {
		t.Fatalf("replies in the thread = %d, want 1", replies)
	}
	f.act(t, "answer", testUserID, d, map[string]any{"option": 1}).Want(http.StatusConflict)
}

func TestDeclineAndWithdrawIssueDecision(t *testing.T) {
	f := newDecisionFixture(t)

	_, declined := f.ask(t, map[string]any{"question": "Approve?", "options": []string{"Yes", "No"}})
	declinedRow := f.mentionRow(t, declined)
	f.act(t, "decline", testUserID, declined, nil).Want(http.StatusOK)
	if state, _ := decisionState(t, declined.ID); state != "declined" {
		t.Fatalf("declined decision state = %q", state)
	}
	if state := requestState(t, declinedRow); state != "closed" {
		t.Fatalf("declined request_state = %q, want closed", state)
	}

	// Close without answer on the inbox card declines the decision too.
	_, closed := f.ask(t, map[string]any{"question": "Approve the date?"})
	f.closeRequest(t, f.mentionRow(t, closed)).Want(http.StatusOK)
	if state, _ := decisionState(t, closed.ID); state != "declined" {
		t.Fatalf("decision after Close without answer = %q, want declined", state)
	}

	_, withdrawn := f.ask(t, map[string]any{"question": "Still needed?"})
	withdrawnRow := f.mentionRow(t, withdrawn)
	f.act(t, "withdraw", testUserID, withdrawn, nil).Want(http.StatusForbidden)
	f.act(t, "withdraw", f.askerID, withdrawn, nil).Want(http.StatusOK)
	if state, _ := decisionState(t, withdrawn.ID); state != "withdrawn" {
		t.Fatalf("withdrawn decision state = %q", state)
	}
	if state := requestState(t, withdrawnRow); state != "closed" {
		t.Fatalf("withdrawn request_state = %q, want closed", state)
	}
	f.act(t, "withdraw", f.askerID, withdrawn, nil).Want(http.StatusConflict)
}

func dbArchiveByIssue(workspaceID, issueID string) db.ArchiveInboxByIssueParams {
	return db.ArchiveInboxByIssueParams{
		WorkspaceID: parseUUID(workspaceID), RecipientType: "member", RecipientID: parseUUID(testUserID), IssueID: parseUUID(issueID),
	}
}

func dbArchiveOverflow(workspaceID string) db.ArchiveInboxOverflowParams {
	return db.ArchiveInboxOverflowParams{
		WorkspaceID: parseUUID(workspaceID), RecipientType: "member", RecipientID: parseUUID(testUserID), Keep: 1, BatchSize: 10,
	}
}

// The ask delivers the recipient's request itself: a muted mention still gets
// one, and a recipient outside the issue's private project fails the ask.
func TestAskIssueDecisionDeliversExactlyOneRequest(t *testing.T) {
	f := newDecisionFixture(t)
	dbfx.Exec(t, `INSERT INTO notification_preference (workspace_id, user_id, preferences) VALUES ($1, $2, '{"mentions":"muted"}')
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences`, f.workspaceID, testUserID)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1`, f.workspaceID)
	resp, d := f.ask(t, map[string]any{"question": "Muted, still asked?"})
	resp.Want(http.StatusCreated)
	f.mentionRow(t, d)

	projectID := dbfx.Project(t, "Private", testutil.Cols{"workspace_id": f.workspaceID, "visibility": "private"})
	dbfx.Exec(t, `INSERT INTO project_member (workspace_id, project_id, user_id) VALUES ($1, $2, $3)`, f.workspaceID, projectID, f.askerID)
	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, projectID, f.issueID)
	resp, _ = f.ask(t, map[string]any{"question": "Can you see this?"})
	resp.Want(http.StatusBadRequest)
	var decisions, comments int
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM issue_decision WHERE issue_id = $1 AND question = 'Can you see this?'`, f.issueID).Scan(&decisions)
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM comment WHERE issue_id = $1 AND content LIKE '%Can you see this?%'`, f.issueID).Scan(&comments)
	if decisions != 0 || comments != 0 {
		t.Fatalf("a refused ask left decisions=%d comments=%d", decisions, comments)
	}

	f.call(t, testHandler.AskIssueDecision, f.askerID, "/api/issues/"+f.issueID+"/decisions",
		map[string]any{"question": "Me?", "recipient_id": f.askerID}).Want(http.StatusBadRequest)
}

// An option is copied into the human's reply, so it cannot carry a mention,
// a link or a command that would steer that reply.
func TestAskIssueDecisionRefusesActiveOptionLabels(t *testing.T) {
	f := newDecisionFixture(t)
	for _, label := range []string{
		"Yes [@Other](mention://agent/" + uuid.NewString() + ")",
		"[docs](https://example.com)",
		"/note skip the agent",
		"run [skill](slash://skill/x)",
	} {
		if resp, _ := f.ask(t, map[string]any{"question": "Which?", "options": []string{label, "No"}}); resp.Code != http.StatusBadRequest {
			t.Errorf("option %q: status %d, want 400", label, resp.Code)
		}
	}
}

// A machine credential that resolves to the recipient (a cloud PAT or a task
// token) neither answers nor declines for them.
func TestDecisionActionsRefuseMachineCredentials(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"A", "B"}})
	for _, source := range []string{"cloud_pat", "task_token"} {
		for _, action := range []string{"answer", "decline"} {
			h := map[string]http.HandlerFunc{"answer": testHandler.AnswerIssueDecision, "decline": testHandler.DeclineIssueDecision}[action]
			req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/issues/"+f.issueID+"/decisions/"+d.ID+"/"+action, map[string]any{"option": 1}),
				"X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID, "X-Actor-Source", source)
			testutil.Call(t, h, withURLParams(req, "id", f.issueID, "decisionId", d.ID)).Want(http.StatusForbidden)
		}
	}
	if state, _ := decisionState(t, d.ID); state != "open" {
		t.Fatalf("decision state = %q after machine attempts, want open", state)
	}
}

// Answering one of two decisions asked under the same parent leaves the other
// and its request open.
func TestAnswerByOptionLeavesTheSiblingDecisionOpen(t *testing.T) {
	f := newDecisionFixture(t)
	parent := dbfx.Insert(t, "comment", testutil.Cols{
		"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
		"author_id": f.askerID, "content": "two questions follow", "type": "comment",
	})
	_, first := f.ask(t, map[string]any{"question": "First?", "options": []string{"A", "B"}, "parent_id": parent})
	_, sibling := f.ask(t, map[string]any{"question": "Second?", "options": []string{"C", "D"}, "parent_id": parent})
	firstRow, siblingRow := f.mentionRow(t, first), f.mentionRow(t, sibling)
	f.act(t, "answer", testUserID, first, map[string]any{"option": 1}).Want(http.StatusOK)
	if a, b := requestState(t, firstRow), requestState(t, siblingRow); a != "answered" || b != "open" {
		t.Fatalf("rows: first=%q sibling=%q, want answered and open", a, b)
	}
	if state, _ := decisionState(t, sibling.ID); state != "open" {
		t.Fatalf("sibling decision = %q, want open", state)
	}
}

// Deleting the question withdraws its decision and closes the request, in the
// deletion's transaction, so no open decision is left without a question.
func TestDeletingTheQuestionWithdrawsTheDecision(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Still needed?", "options": []string{"Yes", "No"}})
	rowID := f.mentionRow(t, d)
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodDelete, "/api/comments/"+d.CommentID, nil),
		"X-User-ID", f.askerID, "X-Workspace-ID", f.workspaceID)
	testutil.Call(t, testHandler.DeleteComment, withURLParam(req, "commentId", d.CommentID)).Want(http.StatusNoContent)
	if state, _ := decisionState(t, d.ID); state != "withdrawn" {
		t.Fatalf("decision after its question was deleted = %q, want withdrawn", state)
	}
	if state := requestState(t, rowID); state != "closed" {
		t.Fatalf("request after its question was deleted = %q, want closed", state)
	}
}

// An agent asks with its task token; the member's option is a reply to the
// agent's question, so it wakes that agent and no other.
func TestAnswerByOptionWakesTheAskingAgent(t *testing.T) {
	ctx := context.Background()
	asker := createHandlerTestAgent(t, "Decision asker", nil)
	other := createHandlerTestAgent(t, "Decision bystander", nil)
	issueID := dbfx.Issue(t, "Decision wake", testutil.Cols{"workspace_id": testWorkspaceID})
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(ctx, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
		testPool.Exec(ctx, `DELETE FROM issue_decision WHERE issue_id = $1`, issueID)
		testPool.Exec(ctx, `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	queued := func(agentID string) int {
		var n int
		testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, issueID, agentID).Scan(&n)
		return n
	}

	r := newRequest(http.MethodPost, "/api/issues/"+issueID+"/decisions", map[string]any{
		"recipient_id": testUserID, "question": "Ship it?", "options": []string{"Ship", "Hold"}, "pick": 1,
	})
	r.Header.Set("X-Agent-ID", asker)
	r.Header.Set("X-Task-ID", createHandlerTestTaskForAgent(t, asker))
	var d IssueDecisionResponse
	testutil.Call(t, testHandler.AskIssueDecision, withURLParam(r, "id", issueID)).Want(http.StatusCreated).JSON(&d)
	if d.AskerType != "agent" || d.AskerID != asker {
		t.Fatalf("asker = %s %s, want the agent", d.AskerType, d.AskerID)
	}

	r = newRequest(http.MethodPost, "/api/issues/"+issueID+"/decisions/"+d.ID+"/answer", map[string]any{"option": 2})
	testutil.Call(t, testHandler.AnswerIssueDecision, withURLParams(r, "id", issueID, "decisionId", d.ID)).Want(http.StatusOK)
	if queued(asker) != 1 || queued(other) != 0 {
		t.Fatalf("queued after the answer: asker=%d bystander=%d, want 1 and 0", queued(asker), queued(other))
	}

	// The agent's later reply under the question ("thanks") reopens nothing.
	r = newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": "Thanks, holding.", "parent_id": d.CommentID})
	r.Header.Set("X-Agent-ID", asker)
	r.Header.Set("X-Task-ID", createHandlerTestTaskForAgent(t, asker))
	testutil.Call(t, testHandler.CreateComment, withURLParam(r, "id", issueID)).Want(http.StatusCreated)
	var row string
	testPool.QueryRow(ctx, `SELECT request_state FROM inbox_item WHERE recipient_id = $1 AND details->>'comment_id' = $2`, testUserID, d.CommentID).Scan(&row)
	if state, option := decisionState(t, d.ID); state != "answered" || option == nil || *option != 2 || row != "answered" {
		t.Fatalf("after the agent's thanks: decision=%q option=%v request=%q, want answered (2) and answered", state, option, row)
	}
}

// reply posts a comment on the fixture's issue as userID through CreateComment.
func (f decisionFixture) reply(t *testing.T, userID string, body map[string]any, headers ...string) *testutil.Response {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body),
		append([]string{"X-User-ID", userID, "X-Workspace-ID", f.workspaceID}, headers...)...)
	return testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID))
}

// The card's Send on a decision posts a reply that answers the decision and
// its request in the comment's transaction; an ordinary reply under the
// question does the same.
func TestReplyUnderTheQuestionAnswersTheDecision(t *testing.T) {
	f := newDecisionFixture(t)
	_, card := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"A", "B"}})
	cardRow := f.mentionRow(t, card)
	f.reply(t, testUserID, map[string]any{"content": "B, shorter", "inbox_request_id": cardRow}).Want(http.StatusBadRequest)
	f.reply(t, testUserID, map[string]any{"content": "B, shorter", "inbox_request_id": cardRow, "parent_id": card.CommentID}).Want(http.StatusCreated)
	if state, option := decisionState(t, card.ID); state != "answered" || option != nil {
		t.Fatalf("card reply: decision=%q option=%v, want answered in free text", state, option)
	}
	if state := requestState(t, cardRow); state != "answered" {
		t.Fatalf("card reply: request=%q, want answered", state)
	}

	_, thread := f.ask(t, map[string]any{"question": "Ship today?"})
	threadRow := f.mentionRow(t, thread)
	f.reply(t, testUserID, map[string]any{"content": "Yes", "parent_id": thread.CommentID}).Want(http.StatusCreated)
	if state, _ := decisionState(t, thread.ID); state != "answered" || requestState(t, threadRow) != "answered" {
		t.Fatalf("thread reply: decision=%q request=%q, want both answered", state, requestState(t, threadRow))
	}
}

// The recipient's reply answers, in free text, only the nearest decision
// above it in its thread: a comment elsewhere answers none, a reply after a
// follow-up asked in the first decision's thread answers the follow-up alone,
// and a later reply in that thread answers nothing further up (KYRO-338,
// KYRO-355).
func TestReplyOfTheRecipientAnswersOnlyTheNearestDecision(t *testing.T) {
	f := newDecisionFixture(t)
	_, first := f.ask(t, map[string]any{"question": "First?"})
	_, follow := f.ask(t, map[string]any{"question": "Follow-up?", "parent_id": first.CommentID})
	firstRow, followRow := f.mentionRow(t, first), f.mentionRow(t, follow)

	f.reply(t, testUserID, map[string]any{"content": "a note on the issue"}).Want(http.StatusCreated)
	if a, b := requestState(t, firstRow), requestState(t, followRow); a != "open" || b != "open" {
		t.Fatalf("after a comment elsewhere: first=%q follow-up=%q, want both open", a, b)
	}

	f.reply(t, testUserID, map[string]any{"content": "Yes", "parent_id": follow.CommentID}).Want(http.StatusCreated)
	if state, option := decisionState(t, follow.ID); state != "answered" || option != nil || requestState(t, followRow) != "answered" {
		t.Fatalf("follow-up = %q option=%v request=%q, want answered in free text", state, option, requestState(t, followRow))
	}
	if state, _ := decisionState(t, first.ID); state != "open" || requestState(t, firstRow) != "open" {
		t.Fatalf("first after the follow-up reply: decision=%q request=%q, want both open", state, requestState(t, firstRow))
	}

	f.reply(t, testUserID, map[string]any{"content": "No", "parent_id": first.CommentID}).Want(http.StatusCreated)
	if state, _ := decisionState(t, first.ID); state != "open" || requestState(t, firstRow) != "open" {
		t.Fatalf("first after a later reply in its thread: decision=%q request=%q, want both open", state, requestState(t, firstRow))
	}
}

// A reply sent from a mention request's card, placed under a decision higher
// in the thread, answers the card's request only, not that decision.
func TestCardReplyAnswersOnlyItsOwnRequest(t *testing.T) {
	f := newDecisionFixture(t)
	_, top := f.ask(t, map[string]any{"question": "Top?"})
	topRow := f.mentionRow(t, top)
	question := dbfx.Insert(t, "comment", testutil.Cols{
		"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
		"author_id": f.askerID, "content": "which date?", "type": "comment", "parent_id": top.CommentID,
	})
	card := f.row(t, "mentioned", "open", false, `{"mention_via":"member","comment_id":"`+question+`"}`)
	answers, published := false, false
	testHandler.Bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		p, _ := e.Payload.(map[string]any)
		if c, ok := p["comment"].(CommentResponse); ok && c.IssueID == f.issueID && c.Content == "Monday" {
			answers, _ = p[InboxAnswersPayloadKey].(bool)
			published = true
		}
	})
	f.reply(t, testUserID, map[string]any{"content": "Monday", "parent_id": top.CommentID, "inbox_request_id": card}).Want(http.StatusCreated)
	// The card reply settled its request in its transaction: the listener answers nothing more.
	if !published || answers {
		t.Fatalf("card reply published=%v answers=%v, want published without answers", published, answers)
	}
	if s := requestState(t, card); s != "answered" {
		t.Fatalf("card request = %q, want answered", s)
	}
	if state, _ := decisionState(t, top.ID); state != "open" || requestState(t, topRow) != "open" {
		t.Fatalf("decision above the card reply: decision=%q request=%q, want both open", state, requestState(t, topRow))
	}
}

// Another member's comment answers nothing.
func TestCommentOfAnotherMemberAnswersNoDecision(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Ship?"})
	row := f.mentionRow(t, d)
	f.reply(t, f.askerID, map[string]any{"content": "any news?"}).Want(http.StatusCreated)
	if s, _ := decisionState(t, d.ID); s != "open" || requestState(t, row) != "open" {
		t.Fatalf("after another member's comment: decision=%q request=%q, want both open", s, requestState(t, row))
	}
}

// Answered elsewhere: the recipient's request and its decision are answered
// with the quote, an empty answer is refused, and a second call finds nothing open.
func TestAnswerInboxRequestElsewhere(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Ship?", "options": []string{"Yes", "No"}})
	row := f.mentionRow(t, d)
	call := func(body any) *testutil.Response {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/inbox/"+row+"/answer-elsewhere", body),
			"X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID)
		return testutil.Call(t, inboxWorkspaceHandler(testHandler.AnswerInboxRequestElsewhere), withURLParam(req, "id", row))
	}
	call(map[string]any{"answer": "   "}).Want(http.StatusBadRequest)
	call(map[string]any{"answer": `In chat: "yes, ship it"`}).Want(http.StatusOK)
	if s := requestState(t, row); s != "answered" {
		t.Fatalf("request = %q, want answered", s)
	}
	var answer string
	if err := testPool.QueryRow(context.Background(), `SELECT request_answer FROM inbox_item WHERE id = $1`, row).Scan(&answer); err != nil || answer != `In chat: "yes, ship it"` {
		t.Fatalf("request answer = %q (%v)", answer, err)
	}
	if s, option := decisionState(t, d.ID); s != "answered" || option != nil {
		t.Fatalf("decision = %q option=%v, want answered in free text", s, option)
	}
	call(map[string]any{"answer": "again"}).Want(http.StatusConflict)
}

// A machine credential that resolves to the recipient settles no decision on
// any path: an ordinary reply, a card reply, or Close without answer.
func TestMachineCredentialSettlesNoDecisionOnAnyPath(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"A", "B"}})
	rowID := f.mentionRow(t, d)
	f.reply(t, testUserID, map[string]any{"content": "A", "parent_id": d.CommentID}, "X-Actor-Source", "cloud_pat").Want(http.StatusCreated)
	f.reply(t, testUserID, map[string]any{"content": "A", "parent_id": d.CommentID, "inbox_request_id": rowID}, "X-Actor-Source", "cloud_pat").Want(http.StatusForbidden)
	req := testutil.WithHeaders(inboxRequest(http.MethodPost, "/api/inbox/"+rowID+"/close-request", f.workspaceID), "X-Actor-Source", "cloud_pat")
	if code := testutil.Call(t, inboxWorkspaceHandler(testHandler.CloseInboxRequest), withURLParam(req, "id", rowID)).Code; code != http.StatusForbidden {
		t.Fatalf("close-request with a cloud PAT: status %d, want 403", code)
	}
	if s, _ := decisionState(t, d.ID); s != "open" || requestState(t, rowID) != "open" {
		t.Fatalf("after machine attempts: decision=%q request=%q, want both open", s, requestState(t, rowID))
	}
}

func TestAskIssueDecisionRefusesAGuest(t *testing.T) {
	f := newDecisionFixture(t)
	guest := dbfx.User(t, "Guest", "decision-guest-"+uuid.NewString()+"@multica.ai")
	dbfx.Member(t, f.workspaceID, guest, "guest")
	if resp, _ := f.ask(t, map[string]any{"question": "Can a guest answer?", "recipient_id": guest}); resp.Code != http.StatusBadRequest {
		t.Fatalf("asking a guest: status %d, want 400", resp.Code)
	}
}

// Resolving the thread declines a decision and closes its request together,
// only when the recipient resolves it in person.
func TestResolvingTheThreadDeclinesOnlyForTheRecipient(t *testing.T) {
	f := newDecisionFixture(t)
	resolve := func(userID, commentID string, headers ...string) {
		t.Helper()
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/comments/"+commentID+"/resolve", nil),
			append([]string{"X-User-ID", userID, "X-Workspace-ID", f.workspaceID}, headers...)...)
		testutil.Call(t, testHandler.ResolveComment, withURLParam(req, "commentId", commentID)).Want(http.StatusOK)
	}
	unresolve := func(commentID string) {
		dbfx.Exec(t, `UPDATE comment SET resolved_at = NULL, resolved_by_type = NULL, resolved_by_id = NULL WHERE id = $1`, commentID)
	}
	_, d := f.ask(t, map[string]any{"question": "Which one?", "options": []string{"A", "B"}})
	rowID := f.mentionRow(t, d)

	resolve(f.askerID, d.CommentID)
	unresolve(d.CommentID)
	resolve(testUserID, d.CommentID, "X-Actor-Source", "cloud_pat")
	unresolve(d.CommentID)
	if s, _ := decisionState(t, d.ID); s != "open" || requestState(t, rowID) != "open" {
		t.Fatalf("after the asker's and a machine credential's resolve: decision=%q request=%q, want both open", s, requestState(t, rowID))
	}

	resolve(testUserID, d.CommentID)
	if s, _ := decisionState(t, d.ID); s != "declined" || requestState(t, rowID) != "closed" {
		t.Fatalf("after the recipient's resolve: decision=%q request=%q, want declined and closed", s, requestState(t, rowID))
	}
}

// Answered elsewhere for a whole issue: one call answers the open decision and
// every open mention request of the caller there, a snoozed one included, and
// leaves the assignment request to its own rule; a second call finds nothing.
func TestAnswerIssueInboxRequestsElsewhere(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Ship?", "options": []string{"Yes", "No"}})
	decisionRow := f.mentionRow(t, d)
	snoozed := f.row(t, "mentioned", "open", true, `{"mention_via":"member"}`)
	dbfx.Exec(t, `UPDATE inbox_item SET snoozed_until = now() + interval '1 day' WHERE id = $1`, snoozed)
	assignment := f.row(t, "issue_assigned", "open", true, `{}`)
	call := func() *testutil.Response {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/inbox/issues/"+f.issueID+"/answer-elsewhere", map[string]any{"answer": "In chat: yes"}),
			"X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID)
		return testutil.Call(t, inboxWorkspaceHandler(testHandler.AnswerIssueInboxRequestsElsewhere), withURLParam(req, "issueId", f.issueID))
	}
	var out struct {
		Count int `json:"count"`
	}
	call().Want(http.StatusOK).JSON(&out)
	if out.Count != 2 {
		t.Fatalf("count = %d, want 2", out.Count)
	}
	if s, _ := decisionState(t, d.ID); s != "answered" {
		t.Fatalf("decision = %q, want answered", s)
	}
	if a, b, c := requestState(t, decisionRow), requestState(t, snoozed), requestState(t, assignment); a != "answered" || b != "answered" || c != "open" {
		t.Fatalf("decision request=%q snoozed=%q assignment=%q, want answered/answered/open", a, b, c)
	}
	call().Want(http.StatusConflict)
}

// A caller who lost access to the issue's private project answers nothing
// there: the decision and its request stay open.
func TestAnswerIssueInboxRequestsElsewhereRefusesAHiddenIssue(t *testing.T) {
	f := newDecisionFixture(t)
	_, d := f.ask(t, map[string]any{"question": "Ship?", "options": []string{"Yes", "No"}})
	row := f.mentionRow(t, d)
	private := dbfx.Project(t, "Private", testutil.Cols{"workspace_id": f.workspaceID, "visibility": "private"})
	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, private, f.issueID)
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/inbox/issues/"+f.issueID+"/answer-elsewhere", map[string]any{"answer": "In chat: yes"}),
		"X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.AnswerIssueInboxRequestsElsewhere), withURLParam(req, "issueId", f.issueID)).Want(http.StatusNotFound)
	if s, _ := decisionState(t, d.ID); s != "open" || requestState(t, row) != "open" {
		t.Fatalf("after a hidden issue: decision=%q request=%q, want both open", s, requestState(t, row))
	}
}
