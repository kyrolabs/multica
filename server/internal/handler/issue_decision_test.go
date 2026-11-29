package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

// mentionRow writes the recipient's mention row for the decision's comment, as
// the notification listener does for the comment the ask posted.
func (f decisionFixture) mentionRow(t *testing.T, d IssueDecisionResponse) string {
	t.Helper()
	return f.row(t, "mentioned", "open", true, `{"mention_via":"member","comment_id":"`+d.CommentID+`"}`)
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
	resp, d := f.ask(t, map[string]any{"question": "Ship the text?", "options": []string{"Ship it", "Rewrite"}, "pick": 1})
	resp.Want(http.StatusCreated)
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
