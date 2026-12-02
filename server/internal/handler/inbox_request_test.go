package handler

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

func archived(t *testing.T, id string) bool {
	t.Helper()
	var a bool
	if err := testPool.QueryRow(context.Background(), `SELECT archived FROM inbox_item WHERE id = $1`, id).Scan(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// Every archive path leaves an open request in place and takes the rest.
func TestArchiveLockKeepsOpenRequests(t *testing.T) {
	mention := `{"mention_via":"member"}`
	call := func(f requestFixture, h http.HandlerFunc, path string) *testutil.Response {
		return testutil.Call(t, inboxWorkspaceHandler(h), inboxRequest(http.MethodPost, path, f.workspaceID))
	}
	for _, tc := range []struct {
		name    string
		ownRow  bool // the row archived is the request, a row of its own: its issue's updates stay
		prepare func(f requestFixture)
		archive func(f requestFixture, openID, updateID string) *testutil.Response
	}{
		{name: "single archive of the issue's update", archive: func(f requestFixture, _, updateID string) *testutil.Response {
			req := inboxRequest(http.MethodPost, "/api/inbox/"+updateID+"/archive", f.workspaceID)
			return testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveInboxItem), withURLParam(req, "id", updateID))
		}},
		{name: "single archive of the request itself", ownRow: true, archive: func(f requestFixture, openID, _ string) *testutil.Response {
			req := inboxRequest(http.MethodPost, "/api/inbox/"+openID+"/archive", f.workspaceID)
			return testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveInboxItem), withURLParam(req, "id", openID))
		}},
		{name: "archive all", archive: func(f requestFixture, _, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveAllInbox, "/api/inbox/archive-all")
		}},
		{name: "archive all read", archive: func(f requestFixture, _, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveAllReadInbox, "/api/inbox/archive-all-read")
		}},
		{name: "archive completed", prepare: func(f requestFixture) {
			dbfx.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, f.issueID)
		}, archive: func(f requestFixture, _, _ string) *testutil.Response {
			return call(f, testHandler.ArchiveCompletedInbox, "/api/inbox/archive-completed")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRequestFixture(t)
			if tc.prepare != nil {
				tc.prepare(f)
			}
			openID := f.row(t, "mentioned", "open", true, mention)
			updateID := f.row(t, "new_comment", "", true, "")
			tc.archive(f, openID, updateID).Want(http.StatusOK)
			if archived(t, openID) {
				t.Fatal("the open request was archived")
			}
			if archived(t, updateID) == tc.ownRow {
				t.Fatalf("update archived = %v, want %v", archived(t, updateID), !tc.ownRow)
			}
		})
	}
}

func TestBulkArchiveReportsOpenRequestsKept(t *testing.T) {
	f := newRequestFixture(t)
	f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
	f.row(t, "issue_assigned", "open", false, "")
	f.row(t, "mentioned", "answered", false, `{"mention_via":"member"}`)
	var resp struct {
		Count int64 `json:"count"`
		Kept  int64 `json:"kept"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveAllInbox), inboxRequest(http.MethodPost, "/api/inbox/archive-all", f.workspaceID)).
		Want(http.StatusOK).JSON(&resp)
	if resp.Count != 1 || resp.Kept != 2 {
		t.Fatalf("count=%d kept=%d, want 1 archived and 2 kept", resp.Count, resp.Kept)
	}
}

// The automatic archive (issue-level) and the inbox limit's trim skip open requests.
func TestAutomaticArchiveAndTrimKeepOpenRequests(t *testing.T) {
	f := newRequestFixture(t)
	ctx := context.Background()
	openID := f.row(t, "mentioned", "open", true, `{"mention_via":"member"}`)
	updateID := f.row(t, "new_comment", "", true, "")
	if _, err := testHandler.Queries.ArchiveInboxByIssue(ctx, db.ArchiveInboxByIssueParams{
		WorkspaceID: parseUUID(f.workspaceID), RecipientType: "member", RecipientID: parseUUID(testUserID), IssueID: parseUUID(f.issueID),
	}); err != nil {
		t.Fatal(err)
	}
	if archived(t, openID) || !archived(t, updateID) {
		t.Fatalf("auto archive: open archived=%v, update archived=%v", archived(t, openID), archived(t, updateID))
	}

	f2 := newRequestFixture(t)
	oldOpen := f2.row(t, "mentioned", "open", true, `{"mention_via":"member"}`)
	dbfx.Exec(t, `UPDATE inbox_item SET created_at = now() - interval '1 day' WHERE id = $1`, oldOpen)
	f2.row(t, "new_comment", "", true, "")
	if _, err := testHandler.Queries.ArchiveInboxOverflow(ctx, db.ArchiveInboxOverflowParams{
		WorkspaceID: parseUUID(f2.workspaceID), RecipientType: "member", RecipientID: parseUUID(testUserID), Keep: 1, BatchSize: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if archived(t, oldOpen) {
		t.Fatal("the trim archived an open request")
	}
}

// The kept count follows the list: a request in a private project the caller
// is not a member of is not counted.
func TestBulkArchiveKeptSkipsHiddenProjects(t *testing.T) {
	f := newRequestFixture(t)
	private := dbfx.Project(t, "Private requests", testutil.Cols{"workspace_id": f.workspaceID, "visibility": "private"})
	hiddenIssue := dbfx.Issue(t, "Hidden issue", testutil.Cols{"workspace_id": f.workspaceID, "project_id": private})
	f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": f.workspaceID, "recipient_type": "member", "recipient_id": testUserID,
		"type": "mentioned", "severity": "info", "issue_id": hiddenIssue, "title": "hidden", "request_state": "open",
	})
	var resp struct {
		Kept int64 `json:"kept"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveAllInbox), inboxRequest(http.MethodPost, "/api/inbox/archive-all", f.workspaceID)).
		Want(http.StatusOK).JSON(&resp)
	if resp.Kept != 1 {
		t.Fatalf("kept = %d, want 1: the private project's request is not visible", resp.Kept)
	}
}

// Updates fill the inbox limit on their own: an older open request is still listed.
func TestListInboxKeepsOpenRequestsPastTheUpdateLimit(t *testing.T) {
	f := newRequestFixture(t)
	request := f.row(t, "mentioned", "open", true, `{"mention_via":"member"}`)
	dbfx.Exec(t, `UPDATE inbox_item SET created_at = now() - interval '1 day' WHERE id = $1`, request)
	dbfx.Exec(t, `
		INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title)
		SELECT $1, 'member', $2, 'new_comment', 'info', $3, 'update ' || g FROM generate_series(1, $4::int) g`,
		f.workspaceID, testUserID, f.issueID, inbox.ActiveLimit+1)
	var items []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox", f.workspaceID)).
		Want(http.StatusOK).JSON(&items)
	found := false
	for _, item := range items {
		found = found || item.ID == request
	}
	if !found || len(items) != inbox.ActiveLimit+1 {
		t.Fatalf("request listed = %v, rows = %d; want the request plus %d updates", found, len(items), inbox.ActiveLimit)
	}
}

// Deleting an update leaves the issue's open and answered requests; an open
// request itself is never deleted.
func TestDeleteKeepsRequests(t *testing.T) {
	f := newRequestFixture(t)
	open := f.row(t, "mentioned", "open", true, `{"mention_via":"member"}`)
	answered := f.row(t, "mentioned", "answered", true, `{"mention_via":"member"}`)
	update := f.row(t, "new_comment", "", true, "")
	del := func(id string) *testutil.Response {
		req := inboxRequest(http.MethodDelete, "/api/inbox/"+id, f.workspaceID)
		return testutil.Call(t, inboxWorkspaceHandler(testHandler.DeleteInboxItem), withURLParam(req, "id", id))
	}
	exists := func(id string) bool {
		var n int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	del(update).Want(http.StatusOK)
	if exists(update) || !exists(open) || !exists(answered) {
		t.Fatalf("after deleting the update: update=%v open=%v answered=%v", exists(update), exists(open), exists(answered))
	}
	del(open).Want(http.StatusConflict)
	if !exists(open) {
		t.Fatal("the open request was deleted")
	}
}

// The card's reply is a comment that carries its request: the answer is
// written with the comment, a retry with the same Idempotency-Key posts it
// once, and a mention made in a comment is answered only in its thread.
func TestReplyFromRequestCard(t *testing.T) {
	f := newRequestFixture(t)
	post := func(body map[string]any, key string) *testutil.Response {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body),
			"X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		return testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID))
	}
	answer := func(id string) (string, string) {
		var state, text *string
		if err := testPool.QueryRow(context.Background(), `SELECT request_state, request_answer FROM inbox_item WHERE id = $1`, id).Scan(&state, &text); err != nil {
			t.Fatal(err)
		}
		deref := func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		}
		return deref(state), deref(text)
	}

	t.Run("description mention, retried", func(t *testing.T) {
		id := f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
		body := map[string]any{"content": "December 16", "inbox_request_id": id}
		post(body, "card-"+id).Want(http.StatusCreated)
		post(body, "card-"+id).Want(http.StatusOK) // the replay
		if state, text := answer(id); state != "answered" || text != "December 16" {
			t.Fatalf("state=%q answer=%q", state, text)
		}
		var n int
		testPool.QueryRow(context.Background(), `SELECT count(*) FROM comment WHERE issue_id = $1 AND content = 'December 16'`, f.issueID).Scan(&n)
		if n != 1 {
			t.Fatalf("comments posted = %d, want 1", n)
		}
	})

	t.Run("comment mention, outside then inside its thread", func(t *testing.T) {
		question := dbfx.Insert(t, "comment", testutil.Cols{
			"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
			"author_id": testUserID, "content": "approve?", "type": "comment",
		})
		elsewhere := dbfx.Insert(t, "comment", testutil.Cols{
			"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
			"author_id": testUserID, "content": "other thread", "type": "comment",
		})
		id := f.row(t, "mentioned", "open", false, `{"mention_via":"member","comment_id":"`+question+`"}`)
		post(map[string]any{"content": "Approved", "inbox_request_id": id}, "").Want(http.StatusBadRequest)
		post(map[string]any{"content": "Approved", "inbox_request_id": id, "parent_id": elsewhere}, "").Want(http.StatusBadRequest)
		if state, _ := answer(id); state != "open" {
			t.Fatalf("state = %q after replies outside the thread, want open", state)
		}
		post(map[string]any{"content": "Approved", "inbox_request_id": id, "parent_id": question}, "").Want(http.StatusCreated)
		if state, text := answer(id); state != "answered" || text != "Approved" {
			t.Fatalf("state=%q answer=%q", state, text)
		}
	})
}

// Only a comment the member typed in person is published as one that can
// answer: not the close note, and not a comment posted with a machine
// credential that resolves to the member, which also answers no decision.
func TestOnlyATypedCommentCanAnswer(t *testing.T) {
	f := newDecisionFixture(t)
	question := dbfx.Insert(t, "comment", testutil.Cols{
		"issue_id": f.issueID, "workspace_id": f.workspaceID, "author_type": "member",
		"author_id": testUserID, "content": "approve?", "type": "comment",
	})
	id := f.row(t, "mentioned", "open", false, `{"mention_via":"member","comment_id":"`+question+`"}`)
	answers := map[string]bool{}
	testHandler.Bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		p, _ := e.Payload.(map[string]any)
		if c, ok := p["comment"].(CommentResponse); ok && c.IssueID == f.issueID {
			a, _ := p[InboxAnswersPayloadKey].(bool)
			answers[c.Content] = a
		}
	})
	f.closeRequest(t, id).Want(http.StatusOK)
	_, d := f.ask(t, map[string]any{"question": "Ship?"})
	row := f.mentionRow(t, d)
	f.reply(t, testUserID, map[string]any{"content": "from a cloud token"}, "X-Actor-Source", "cloud_pat").Want(http.StatusCreated)
	if s, _ := decisionState(t, d.ID); s != "open" || requestState(t, row) != "open" {
		t.Fatalf("after a machine-credential comment: decision=%q request=%q, want both open", s, requestState(t, row))
	}
	f.reply(t, testUserID, map[string]any{"content": "typed"}).Want(http.StatusCreated)
	want := map[string]bool{closedWithoutAnswerNote: false, "from a cloud token": false, "typed": true}
	for content, a := range want {
		if got, ok := answers[content]; !ok || got != a {
			t.Errorf("%q: answers=%v (published %v), want %v", content, got, ok, a)
		}
	}
}

// The upgrade backfill opens the requests still waiting when it runs, also
// bringing back the ones the old server archived, and leaves those already
// handled, and old mentions on done issues, as they were. It runs in a
// transaction that is rolled back, since it reads every workspace's rows.
func TestRequestBackfillAtUpgrade(t *testing.T) {
	f := newRequestFixture(t)
	ctx := context.Background()
	sql, err := os.ReadFile("../../migrations/759_inbox_item_request_backfill.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ws, me := f.workspaceID, testUserID
	doneIssue := dbfx.Issue(t, "Done issue", testutil.Cols{"workspace_id": ws, "status": "done"})
	otherIssue := dbfx.Issue(t, "Someone else's", testutil.Cols{"workspace_id": ws, "status": "todo"})
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'member', assignee_id = $2, status = 'todo' WHERE id = $1`, f.issueID, me)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'member', assignee_id = gen_random_uuid() WHERE id = $1`, otherIssue)
	appRequest := func(status string) string {
		var id string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO app_action_request (workspace_id, status, task_id, agent_id, approver_user_id, account_scope, toolkit_slug, expires_at)
			VALUES ($1, $2, gen_random_uuid(), gen_random_uuid(), $3, 'personal', 'gmail', now() + interval '1 day') RETURNING id`,
			ws, status, me).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM app_action_request WHERE id = $1`, id) })
		return id
	}
	legacy := func(issueID, notifType, details string, archived bool) string {
		return dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": ws, "recipient_type": "member", "recipient_id": me, "archived": archived,
			"type": notifType, "severity": "info", "issue_id": issueID, "title": notifType, "details": details,
			"created_at": time.Now().Add(-time.Hour),
		})
	}
	comment := func(issueID string, parent any, author string) string {
		cols := testutil.Cols{"issue_id": issueID, "workspace_id": ws, "author_type": "member", "author_id": author, "content": "c", "type": "comment"}
		if parent != nil {
			cols["parent_id"] = parent
		}
		return dbfx.Insert(t, "comment", cols)
	}
	mention := func(commentID string) string { return `{"mention_via":"member","comment_id":"` + commentID + `"}` }
	// Assigned, reassigned away, then assigned back: two assignment rows, of
	// which only the later one is the current assignment.
	supersededAssignment := legacy(f.issueID, "issue_assigned", `{}`, true)
	dbfx.Exec(t, `UPDATE inbox_item SET created_at = now() - interval '3 hours' WHERE id = $1`, supersededAssignment)
	question := "[@me](mention://member/" + me + ") can you pick the launch date?"
	dbfx.Exec(t, `UPDATE issue SET description = $2 WHERE id = $1`, f.issueID, "Background.\n  \n"+question)
	asked := comment(f.issueID, nil, uuid.NewString())
	answeredQ := comment(f.issueID, nil, uuid.NewString())
	comment(f.issueID, answeredQ, me)
	oldQ := comment(doneIssue, nil, uuid.NewString())

	type want struct {
		state    string
		archived bool
	}
	cases := map[string]struct {
		id   string
		want want
	}{
		"active pending app":        {legacy(f.issueID, "app_action_requested", `{"request_id":"`+appRequest("pending")+`"}`, false), want{"open", false}},
		"archived pending app":      {legacy(f.issueID, "app_action_requested", `{"request_id":"`+appRequest("pending")+`"}`, true), want{"open", false}},
		"archived decided app":      {legacy(f.issueID, "app_action_requested", `{"request_id":"`+appRequest("approved")+`"}`, true), want{"", true}},
		"archived held assignment":  {legacy(f.issueID, "issue_assigned", `{}`, true), want{"open", false}},
		"superseded assignment":     {supersededAssignment, want{"", true}},
		"archived lost assignment":  {legacy(otherIssue, "issue_assigned", `{}`, true), want{"", true}},
		"archived waiting mention":  {legacy(f.issueID, "mentioned", mention(asked), true), want{"open", false}},
		"archived answered mention": {legacy(f.issueID, "mentioned", mention(answeredQ), true), want{"", true}},
		"archived mention, done":    {legacy(doneIssue, "mentioned", mention(oldQ), true), want{"", true}},
		"active description":        {legacy(f.issueID, "mentioned", `{"mention_via":"member"}`, false), want{"open", false}},
		"broadcast mention":         {legacy(f.issueID, "mentioned", `{"mention_via":"all","comment_id":"`+asked+`"}`, true), want{"", true}},
		"update":                    {legacy(f.issueID, "new_comment", `{}`, true), want{"", true}},
	}

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	var description string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(body, '') FROM inbox_item WHERE id = $1`, cases["active description"].id).Scan(&description); err != nil {
		t.Fatal(err)
	}
	if description != question {
		t.Errorf("legacy description mention body = %q, want its question", description)
	}
	for name, c := range cases {
		var state *string
		var got want
		if err := tx.QueryRow(ctx, `SELECT request_state, archived FROM inbox_item WHERE id = $1`, c.id).Scan(&state, &got.archived); err != nil {
			t.Fatal(err)
		}
		if state != nil {
			got.state = *state
		}
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}

// KYRO-359: once no question on the issue is open, an answered request is
// one of its issue's updates: archiving the issue's row takes it too.
func TestAnsweredRequestJoinsIssueArchive(t *testing.T) {
	f := newRequestFixture(t)
	answered := f.row(t, "mentioned", "answered", true, `{"mention_via":"member"}`)
	thanks := f.row(t, "new_comment", "", false, "")
	req := inboxRequest(http.MethodPost, "/api/inbox/"+thanks+"/archive", f.workspaceID)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveInboxItem), withURLParam(req, "id", thanks)).Want(http.StatusOK)
	if !archived(t, answered) || !archived(t, thanks) {
		t.Fatalf("archiving the issue's row: answer archived=%v, update archived=%v; want true/true", archived(t, answered), archived(t, thanks))
	}
}

// KYRO-359: while the issue still has an open request, its answered request
// stays in the running list of questions: the auto-archive on an agent
// trigger, and archiving the answer by hand, leave it. Once the last request
// closes, the same auto-archive takes it with the rest of the issue's row.
func TestAnsweredRequestStaysWhileIssueHasOpenRequest(t *testing.T) {
	f := newRequestFixture(t)
	answered := f.row(t, "mentioned", "answered", true, `{"mention_via":"member"}`)
	open := f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
	update := f.row(t, "new_comment", "", false, "")
	autoArchive := func() {
		inbox.ArchiveActorIssueInbox(context.Background(), testHandler.Queries, nil, f.workspaceID, f.issueID,
			"member", testUserID, inbox.AutoArchiveAgentTriggerPref)
	}

	autoArchive()
	if archived(t, answered) || archived(t, open) || !archived(t, update) {
		t.Fatalf("agent-trigger archive with a question open: answer=%v open=%v update=%v; want false/false/true",
			archived(t, answered), archived(t, open), archived(t, update))
	}
	req := inboxRequest(http.MethodPost, "/api/inbox/"+answered+"/archive", f.workspaceID)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveInboxItem), withURLParam(req, "id", answered)).Want(http.StatusOK)
	if archived(t, answered) {
		t.Fatal("archiving the answer by hand took it out of the running list")
	}

	dbfx.Exec(t, `UPDATE inbox_item SET request_state = 'answered', request_closed_at = now() WHERE id = $1`, open)
	autoArchive()
	if !archived(t, answered) || !archived(t, open) {
		t.Fatalf("agent-trigger archive after the last answer: answers archived=%v/%v; want true/true", archived(t, answered), archived(t, open))
	}
}

// KYRO-359: an archived answer is listed in its issue's group, next to an
// open request on the issue, and restoring the group brings it back.
func TestArchivedAnswerJoinsItsIssueGroup(t *testing.T) {
	f := newRequestFixture(t)
	answered := f.row(t, "mentioned", "answered", true, `{"mention_via":"member"}`)
	f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
	archivedUpdate := f.row(t, "new_comment", "", true, "")
	dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE id = ANY($1::uuid[])`, []string{answered, archivedUpdate})

	var page struct {
		Items []InboxItemResponse `json:"items"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInboxPage), inboxRequest(http.MethodGet, "/api/inbox/archived/page", f.workspaceID)).
		Want(http.StatusOK).JSON(&page)
	groups := map[string]bool{}
	for _, item := range page.Items {
		if item.IssueID != nil {
			groups[*item.IssueID] = true
		}
	}
	if len(groups) != 1 || !groups[f.issueID] {
		t.Fatalf("archived page groups = %v, want the one issue", groups)
	}

	req := inboxRequest(http.MethodPost, "/api/inbox/"+answered+"/unarchive", f.workspaceID)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.UnarchiveInboxItem), withURLParam(req, "id", answered)).Want(http.StatusOK)
	if archived(t, answered) || archived(t, archivedUpdate) {
		t.Fatalf("restore: answer archived=%v, update archived=%v; want the whole group back", archived(t, answered), archived(t, archivedUpdate))
	}
}

// Open requests are paged, never capped: every one is reachable however many
// there are, and the paged live list carries only updates.
func TestListInboxRequestsPagesThroughEveryRequest(t *testing.T) {
	f := newRequestFixture(t)
	defer func(size int32) { inbox.OpenRequestPageSize = size }(inbox.OpenRequestPageSize)
	inbox.OpenRequestPageSize = 2
	want := map[string]bool{}
	for i := 0; i < 5; i++ {
		id := f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
		dbfx.Exec(t, `UPDATE inbox_item SET created_at = now() - make_interval(mins => $2) WHERE id = $1`, id, i)
		want[id] = true
	}
	update := f.row(t, "new_comment", "", false, "")

	got := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("paging did not end")
		}
		path := "/api/inbox/requests"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		var page InboxRequestsPage
		testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInboxRequests), inboxRequest(http.MethodGet, path, f.workspaceID)).
			Want(http.StatusOK).JSON(&page)
		for _, item := range page.Items {
			if got[item.ID] {
				t.Fatalf("request %s on two pages", item.ID)
			}
			got[item.ID] = true
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if len(got) != len(want) {
		t.Fatalf("paged %d requests, want %d", len(got), len(want))
	}

	var live []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox?requests=paged", f.workspaceID)).
		Want(http.StatusOK).JSON(&live)
	if len(live) != 1 || live[0].ID != update {
		t.Fatalf("paged live list = %d rows, want only the update", len(live))
	}
}

// A request closed in another tab between the check and the write: the reply
// is rolled back with a conflict rather than posted as an answer.
func TestReplyLosingToACloseIsRolledBack(t *testing.T) {
	f := newRequestFixture(t)
	id := f.row(t, "mentioned", "open", false, `{"mention_via":"member"}`)
	beforeInboxReplyAnswer = func() {
		dbfx.Exec(t, `UPDATE inbox_item SET request_state = 'closed' WHERE id = $1`, id)
	}
	t.Cleanup(func() { beforeInboxReplyAnswer = nil })
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments",
		map[string]any{"content": "too late", "inbox_request_id": id}), "X-User-ID", testUserID, "X-Workspace-ID", f.workspaceID)
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusConflict)
	var n int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM comment WHERE issue_id = $1 AND content = 'too late'`, f.issueID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 || requestState(t, id) != "closed" {
		t.Fatalf("comments = %d, state = %q; want the reply rolled back and the request still closed", n, requestState(t, id))
	}
}
