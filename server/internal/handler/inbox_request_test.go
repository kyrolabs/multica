package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type requestFixture struct {
	workspaceID string
	issueID     string
}

func newRequestFixture(t *testing.T) requestFixture {
	t.Helper()
	workspaceID := dbfx.Workspace(t, "Inbox requests", "inbox-requests-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE workspace_id = $1`, workspaceID)
	return requestFixture{
		workspaceID: workspaceID,
		issueID:     dbfx.Issue(t, "Request issue", testutil.Cols{"workspace_id": workspaceID}),
	}
}

// row inserts one of the caller's rows on the fixture's issue; state "" is a
// row that is not a request.
func (f requestFixture) row(t *testing.T, notifType, state string, read bool, details string) string {
	t.Helper()
	cols := testutil.Cols{
		"workspace_id": f.workspaceID, "recipient_type": "member", "recipient_id": testUserID,
		"type": notifType, "severity": "info", "issue_id": f.issueID, "title": notifType, "read": read,
	}
	if state != "" {
		cols["request_state"] = state
	}
	if details != "" {
		cols["details"] = details
	}
	return dbfx.Insert(t, "inbox_item", cols)
}

func (f requestFixture) closeRequest(t *testing.T, id string) *testutil.Response {
	t.Helper()
	req := inboxRequest(http.MethodPost, "/api/inbox/"+id+"/close-request", f.workspaceID)
	return testutil.Call(t, inboxWorkspaceHandler(testHandler.CloseInboxRequest), withURLParam(req, "id", id))
}

func requestState(t *testing.T, id string) string {
	t.Helper()
	var state *string
	if err := testPool.QueryRow(context.Background(), `SELECT request_state FROM inbox_item WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state == nil {
		return ""
	}
	return *state
}

func TestCloseInboxRequestPostsNoteInThread(t *testing.T) {
	f := newRequestFixture(t)
	question := dbfx.Insert(t, "comment", testutil.Cols{
		"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
		"author_id": testUserID, "content": "approve?", "type": "comment",
	})
	id := f.row(t, "mentioned", "open", false, `{"mention_via":"member","comment_id":"`+question+`"}`)

	f.closeRequest(t, id).Want(http.StatusOK)
	if got := requestState(t, id); got != "closed" {
		t.Fatalf("request_state = %q, want closed", got)
	}
	var notes int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM comment WHERE parent_id = $1 AND content = $2 AND author_id = $3`,
		question, closedWithoutAnswerNote, testUserID).Scan(&notes); err != nil {
		t.Fatal(err)
	}
	if notes != 1 {
		t.Fatalf("notes in the thread = %d, want 1", notes)
	}

	f.closeRequest(t, id).Want(http.StatusConflict)
}
