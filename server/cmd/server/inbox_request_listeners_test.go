package main

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newInboxRequestBus(t *testing.T, queries *db.Queries) *events.Bus {
	t.Helper()
	bus := newNotificationBus(t, queries)
	registerInboxRequestListeners(bus, queries, testPool)
	return bus
}

// insertRequestComment writes a comment and publishes it as the HTTP handler
// does for one typed in person, returning its id.
func insertRequestComment(t *testing.T, bus *events.Bus, issueID, authorType, authorID, parentID, content string) string {
	t.Helper()
	var id string
	var parent any
	if parentID != "" {
		parent = parentID
	}
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id)
		VALUES ($1, $2, $3, $4, $5, 'comment', $6) RETURNING id
	`, issueID, testWorkspaceID, authorType, authorID, content, parent).Scan(&id); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	resp := handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: authorType, AuthorID: authorID, Content: content, Type: "comment"}
	if parentID != "" {
		resp.ParentID = &parentID
	}
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: authorType, ActorID: authorID,
		Payload: map[string]any{"comment": resp, "issue_title": "request test", "issue_status": "todo",
			handler.InboxAnswersPayloadKey: authorType == "member"},
	})
	return id
}

// requestRows maps each of the recipient's rows on the issue to its state.
func requestRows(t *testing.T, issueID, recipientID string) (open, answered, closed int, answer string) {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT COALESCE(request_state, ''), COALESCE(request_answer, ''), archived FROM inbox_item
		WHERE issue_id = $1 AND recipient_id = $2`, issueID, recipientID)
	if err != nil {
		t.Fatalf("query requests: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state, a string
		var archived bool
		if err := rows.Scan(&state, &a, &archived); err != nil {
			t.Fatal(err)
		}
		switch state {
		case "open":
			open++
		case "answered":
			answered++
			answer = a
		case "closed":
			closed++
		}
	}
	return
}

func mentionOf(id string) string { return "[@S](mention://member/" + id + ")" }

// The recipient's reply under the request's comment answers it, his comment
// elsewhere on the issue does not, and a later "Thanks" does not reopen it.
func TestInboxRequest_HisReplyInTheThreadAnswersAndThanksDoesNotReopen(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-reply@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	// Two questions in one comment are one request.
	question := insertRequestComment(t, bus, issueID, "member", testUserID, "",
		mentionOf(stephane)+" approve the text? And the date?")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("open requests after the mention = %d, want 1", open)
	}

	// Someone else's comment answers nothing.
	insertRequestComment(t, bus, issueID, "member", testUserID, "", "a note from someone else")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("another member's comment closed the request")
	}

	// His comment outside the thread answers nothing.
	insertRequestComment(t, bus, issueID, "member", stephane, "", "an unrelated note")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("his comment outside the thread closed the request")
	}

	// His reply in the thread answers it.
	insertRequestComment(t, bus, issueID, "member", stephane, question, "Approved")
	open, answered, _, answer := requestRows(t, issueID, stephane)
	if open != 0 || answered != 1 || answer != "Approved" {
		t.Fatalf("after his comment: open=%d answered=%d answer=%q", open, answered, answer)
	}

	insertRequestComment(t, bus, issueID, "member", testUserID, question, "Thanks")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 0 || answered != 1 {
		t.Fatalf("the thanks reopened the request: open=%d answered=%d", open, answered)
	}
}

func TestInboxRequest_BroadcastMentionIsNotARequest(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-all@multica.ai"
	member := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	insertRequestComment(t, bus, issueID, "member", testUserID, "", "[@all](mention://all/all) heads up")
	if open, _, _, _ := requestRows(t, issueID, member); open != 0 {
		t.Fatalf("an @all mention opened %d requests", open)
	}
}

// A notice ("No reply needed") reaches the member as an update and opens no
// request; a real question still opens one (KYRO-363).
func TestInboxRequest_NoticeIsNotARequest(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-notice@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	insertRequestComment(t, bus, issueID, "member", testUserID, "",
		mentionOf(stephane)+" KYRO-358: information before the test send.\n\nNo reply needed.")
	var rows int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item
		WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned' AND request_state IS NULL`,
		issueID, stephane).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 0 || rows != 1 {
		t.Fatalf("notice: open requests=%d, update rows=%d, want 0 and 1", open, rows)
	}

	insertRequestComment(t, bus, issueID, "member", testUserID, "",
		mentionOf(stephane)+` KYRO-358: send to the full list? Reply "1" or "2".`)
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("question after a notice: open requests=%d, want 1", open)
	}
}

func TestInboxRequest_ResolvedThreadCloses(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-resolve@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	question := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" which one?")
	resolution := insertRequestComment(t, bus, issueID, "member", testUserID, question, "Going with A")
	bus.Publish(events.Event{
		Type: protocol.EventCommentResolved, WorkspaceID: testWorkspaceID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: resolution, IssueID: issueID}},
	})
	if open, _, closed, _ := requestRows(t, issueID, stephane); open != 0 || closed != 1 {
		t.Fatalf("after resolve: open=%d closed=%d", open, closed)
	}
}

// A done or cancelled issue closes its open mention requests; another
// status leaves them open.
func TestInboxRequest_ClosedIssueClosesMentionRequests(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-closed-issue@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })

	for _, tc := range []struct {
		status             string
		wantOpen, wantShut int
	}{
		{status: "in_review", wantOpen: 1},
		{status: "done", wantShut: 1},
		{status: "cancelled", wantShut: 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
			insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" ship it?")
			if _, err := testPool.Exec(context.Background(), `UPDATE issue SET status = $2 WHERE id = $1`, issueID, tc.status); err != nil {
				t.Fatal(err)
			}
			publishIssueUpdate(bus, issueID, tc.status, testUserID, map[string]any{"status_changed": true})
			if open, _, closed, _ := requestRows(t, issueID, stephane); open != tc.wantOpen || closed != tc.wantShut {
				t.Fatalf("open=%d closed=%d, want %d/%d", open, closed, tc.wantOpen, tc.wantShut)
			}
		})
	}
}

func TestInboxRequest_AssignmentClosesWhenDoneOrReassigned(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-assign@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })

	for _, tc := range []struct {
		name                   string
		status, assigneeID     string
		wantOpen, wantClosed   int
		assigneeChanged, moved bool
	}{
		{name: "still his", status: "in_progress", assigneeID: stephane, wantOpen: 1, moved: true},
		{name: "done", status: "done", assigneeID: stephane, wantClosed: 1, moved: true},
		{name: "reassigned", status: "todo", assigneeID: testUserID, wantClosed: 1, assigneeChanged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
			if _, err := testPool.Exec(context.Background(),
				`UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1`, issueID, stephane); err != nil {
				t.Fatal(err)
			}
			publishIssueUpdate(bus, issueID, "todo", stephane, map[string]any{"assignee_changed": true})
			if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
				t.Fatalf("assignment opened %d requests, want 1", open)
			}

			if _, err := testPool.Exec(context.Background(),
				`UPDATE issue SET status = $2, assignee_id = $3 WHERE id = $1`, issueID, tc.status, tc.assigneeID); err != nil {
				t.Fatal(err)
			}
			publishIssueUpdate(bus, issueID, tc.status, tc.assigneeID, map[string]any{
				"status_changed": tc.moved, "assignee_changed": tc.assigneeChanged,
			})
			if open, _, closed, _ := requestRows(t, issueID, stephane); open != tc.wantOpen || closed != tc.wantClosed {
				t.Fatalf("open=%d closed=%d, want %d/%d", open, closed, tc.wantOpen, tc.wantClosed)
			}
		})
	}
}

func publishIssueUpdate(bus *events.Bus, issueID, status, assigneeID string, flags map[string]any) {
	member := "member"
	payload := map[string]any{"issue": handler.IssueResponse{
		ID: issueID, WorkspaceID: testWorkspaceID, Title: "request test", Status: status,
		AssigneeType: &member, AssigneeID: &assigneeID,
	}}
	for k, v := range flags {
		payload[k] = v
	}
	bus.Publish(events.Event{
		Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
		Payload: payload,
	})
}

// The note "Close without answer" leaves answers no other request, and a
// plain comment of the recipient answers none either, a mention made in the
// description included.
func TestInboxRequest_CloseNoteAndPlainCommentAnswerNothing(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-closenote@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	question := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" first?")
	insertRequestComment(t, bus, issueID, "member", testUserID, question, mentionOf(stephane)+" and second?")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details, request_state)
		VALUES ($1, 'member', $2, 'mentioned', 'info', $3, 'description', '{"mention_via":"member"}', 'open')`,
		testWorkspaceID, stephane, issueID); err != nil {
		t.Fatal(err)
	}
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 3 {
		t.Fatalf("open requests = %d, want 3", open)
	}

	var noteID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id)
		VALUES ($1, $2, 'member', $3, 'Closed without an answer.', 'comment', $4) RETURNING id`,
		issueID, testWorkspaceID, stephane, question).Scan(&noteID); err != nil {
		t.Fatal(err)
	}
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: stephane,
		Payload: map[string]any{
			"comment": handler.CommentResponse{ID: noteID, IssueID: issueID, AuthorType: "member", AuthorID: stephane, Content: "Closed without an answer.", ParentID: &question},
		},
	})
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 3 || answered != 0 {
		t.Fatalf("after the close note: open=%d answered=%d, want all 3 still open", open, answered)
	}
	insertRequestComment(t, bus, issueID, "member", stephane, "", "a plain comment on the issue")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 3 || answered != 0 {
		t.Fatalf("after his plain comment: open=%d answered=%d, want all 3 still open", open, answered)
	}
}

// A comment published without InboxAnswersPayloadKey (a machine credential,
// a decision action) answers nothing, and a comment answers only the requests
// raised before it, however late its event is handled.
func TestInboxRequest_AnswersOnlyTypedCommentsAndEarlierRequests(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-order@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	publish := func(id, content string, answers bool) {
		bus.Publish(events.Event{
			Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: stephane,
			Payload: map[string]any{
				"comment":                      handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: "member", AuthorID: stephane, Content: content, Type: "comment"},
				handler.InboxAnswersPayloadKey: answers,
			},
		})
	}
	insert := func(parentID, content string) string {
		var id string
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id)
			VALUES ($1, $2, 'member', $3, $4, 'comment', $5) RETURNING id`,
			issueID, testWorkspaceID, stephane, content, parentID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	first := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" first?")
	publish(insert(first, "from a cloud token"), "from a cloud token", false)
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 1 || answered != 0 {
		t.Fatalf("an untyped comment answered: open=%d answered=%d", open, answered)
	}

	// His comment is written, then a newer question lands before its event is handled.
	older := insert(first, "Yes to the first")
	insertRequestComment(t, bus, issueID, "member", testUserID, first, mentionOf(stephane)+" second?")
	publish(older, "Yes to the first", true)
	if open, answered, _, answer := requestRows(t, issueID, stephane); open != 1 || answered != 1 || answer != "Yes to the first" {
		t.Fatalf("after the older comment: open=%d answered=%d answer=%q, want the newer request open", open, answered, answer)
	}
}

// KYRO-338: two requests on one issue, in two threads. His reply in one
// thread answers only that thread's request; the other stays open. In one
// thread, his reply answers only the nearest question above it, and once that
// one is answered a later reply answers nothing further up.
func TestInboxRequest_TwoRequestsOneIssueHisReplyAnswersOnlyItsOwn(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-two-on-issue@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	state := func(commentID string) string {
		t.Helper()
		var s string
		if err := testPool.QueryRow(context.Background(), `
			SELECT request_state FROM inbox_item
			WHERE issue_id = $1 AND recipient_id = $2 AND details->>'comment_id' = $3`,
			issueID, stephane, commentID).Scan(&s); err != nil {
			t.Fatalf("request of %s: %v", commentID, err)
		}
		return s
	}

	report := insertRequestComment(t, bus, issueID, "member", testUserID, "", "Release report")
	pmu := insertRequestComment(t, bus, issueID, "member", testUserID, report, mentionOf(stephane)+" may the check use the loader access? Reply 1 or 2.")
	email2 := insertRequestComment(t, bus, issueID, "member", testUserID, "", "Email draft")
	ticket := insertRequestComment(t, bus, issueID, "member", testUserID, email2, mentionOf(stephane)+" everywhere or only in the email? Reply 1 or 2.")

	insertRequestComment(t, bus, issueID, "member", stephane, email2, "1")
	if got := state(ticket); got != "answered" {
		t.Fatalf("ticket request after his reply in its thread = %q, want answered", got)
	}
	if got := state(pmu); got != "open" {
		t.Fatalf("PMU request after his reply in the other thread = %q, want open", got)
	}

	// A follow-up asked under the PMU question: his reply answers it alone.
	follow := insertRequestComment(t, bus, issueID, "member", testUserID, report, mentionOf(stephane)+" and from which date?")
	insertRequestComment(t, bus, issueID, "member", stephane, report, "Monday")
	if got := state(follow); got != "answered" {
		t.Fatalf("follow-up after his reply = %q, want answered", got)
	}
	if got := state(pmu); got != "open" {
		t.Fatalf("PMU request after his reply to the follow-up = %q, want open", got)
	}
	// A second reply under the answered follow-up still stops there.
	insertRequestComment(t, bus, issueID, "member", stephane, report, "Monday at 9")
	if got := state(pmu); got != "open" {
		t.Fatalf("PMU request after a second reply to the follow-up = %q, want open", got)
	}
}

// KYRO-355: his reply typed in a thread's reply box (its parent is the
// thread's first comment) answers the question an agent asked as a reply in
// that thread. An agent's reply in the thread answers nothing.
func TestInboxRequest_HisThreadReplyAnswersTheQuestionAboveIt(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-thread-reply@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	root := insertRequestComment(t, bus, issueID, "member", stephane, "", "get the access and dont move gcloud.")
	insertRequestComment(t, bus, issueID, "agent", agentID, root, "OK, I apply it.")
	insertRequestComment(t, bus, issueID, "agent", agentID, root, mentionOf(stephane)+" may I sign the app? Reply 1 or 2.")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("open requests after the question = %d, want 1", open)
	}

	insertRequestComment(t, bus, issueID, "agent", agentID, root, "Waiting for your answer.")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 1 || answered != 0 {
		t.Fatalf("an agent reply in the thread: open=%d answered=%d, want 1/0", open, answered)
	}

	insertRequestComment(t, bus, issueID, "member", stephane, root, "yes")
	open, answered, closed, answer := requestRows(t, issueID, stephane)
	if open != 0 || answered != 1 || closed != 0 || answer != "yes" {
		t.Fatalf("after his thread reply: open=%d answered=%d closed=%d answer=%q, want 0/1/0 \"yes\"", open, answered, closed, answer)
	}
}

// A mention in the description carries the paragraph that asks its
// recipient, on the issue-created and issue-updated listeners alike, so its
// row shows the question rather than only "Mentioned".
func TestInboxRequest_DescriptionMentionCarriesItsParagraph(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	emailA, emailB := "request-description-a@multica.ai", "request-description-b@multica.ai"
	alice, bob := createNotificationMember(t, emailA), createNotificationMember(t, emailB)
	t.Cleanup(func() { cleanupTestUser(t, emailA); cleanupTestUser(t, emailB) })
	body := func(issueID, recipient string) string {
		t.Helper()
		var b, state string
		if err := testPool.QueryRow(context.Background(), `
			SELECT COALESCE(body, ''), COALESCE(request_state, '') FROM inbox_item
			WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned'`, issueID, recipient).Scan(&b, &state); err != nil {
			t.Fatalf("mention row for %s: %v", recipient, err)
		}
		if state != "open" {
			t.Fatalf("request_state = %q, want open", state)
		}
		return b
	}
	askAlice := mentionOf(alice) + " can you pick the launch date?"
	askBob := mentionOf(bob) + " can you review the copy?"
	// The blank line between the two questions holds spaces: still a paragraph break.
	description := "Background on the launch.\n\n" + askAlice + "\n  \n" + askBob
	issueResponse := func(issueID string, description *string) handler.IssueResponse {
		return handler.IssueResponse{ID: issueID, WorkspaceID: testWorkspaceID, Title: "request test", Status: "todo", Description: description}
	}

	t.Run("issue created", func(t *testing.T) {
		issueID := createTestIssue(t, testWorkspaceID, testUserID)
		t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
		bus.Publish(events.Event{
			Type: protocol.EventIssueCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
			Payload: map[string]any{"issue": issueResponse(issueID, &description)},
		})
		if got := body(issueID, alice); got != askAlice {
			t.Fatalf("alice's row = %q, want her question", got)
		}
		if got := body(issueID, bob); got != askBob {
			t.Fatalf("bob's row = %q, want his question", got)
		}
	})

	t.Run("issue edited", func(t *testing.T) {
		issueID := createTestIssue(t, testWorkspaceID, testUserID)
		t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
		previous := "Background on the launch."
		bus.Publish(events.Event{
			Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
			Payload: map[string]any{
				"issue":               issueResponse(issueID, &description),
				"description_changed": true,
				"prev_description":    &previous,
			},
		})
		if got := body(issueID, alice); got != askAlice {
			t.Fatalf("alice's row = %q, want her question", got)
		}
		if got := body(issueID, bob); got != askBob {
			t.Fatalf("bob's row = %q, want his question", got)
		}
	})
}

// KYRO-359: the "Needs you" count is a count of issues. Three questions on
// one issue count once; the issue leaves the count only when its last open
// question is answered.
func TestInboxRequest_ThreeQuestionsOnOneIssueCountOnce(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-one-row@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	needsYou := func() int64 {
		t.Helper()
		rows, err := queries.CountUnreadInboxByWorkspace(context.Background(), parseUUID(stephane))
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		for _, r := range rows {
			if util.UUIDToString(r.WorkspaceID) == testWorkspaceID {
				return r.Count
			}
		}
		return 0
	}

	var questions []string
	for _, q := range []string{"approve the text?", "and the date?", "and the price?"} {
		questions = append(questions, insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" "+q))
	}
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 3 {
		t.Fatalf("open questions = %d, want 3", open)
	}
	if n := needsYou(); n != 1 {
		t.Fatalf("Needs you with 3 questions on one issue = %d, want 1", n)
	}

	insertRequestComment(t, bus, issueID, "member", stephane, questions[0], "yes")
	insertRequestComment(t, bus, issueID, "member", stephane, questions[1], "Monday")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 1 || answered != 2 {
		t.Fatalf("after 2 answers: open=%d answered=%d, want 1/2", open, answered)
	}
	if n := needsYou(); n != 1 {
		t.Fatalf("Needs you with 1 question left = %d, want 1", n)
	}

	insertRequestComment(t, bus, issueID, "member", stephane, questions[2], "10 euros")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 0 || answered != 3 {
		t.Fatalf("after the last answer: open=%d answered=%d, want 0/3", open, answered)
	}
	if n := needsYou(); n != 0 {
		t.Fatalf("Needs you after the last answer = %d, want 0", n)
	}
}

// A deleted comment, or an edit that drops a member's mention, takes back the
// mention rows it wrote; an edit that keeps the mention, and the mentions of
// other comments, stay (KYRO-369).
func TestInboxRequest_DeletedOrEditedMentionLeavesTheInbox(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-forget@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	mentionRows := func() (n int) {
		t.Helper()
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item
			WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned'`, issueID, stephane).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	edited := func(id, content string, deleted bool) {
		resp := handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: "member", AuthorID: testUserID, Content: content, Type: "comment"}
		if deleted {
			now := "2026-12-03T00:00:00Z"
			resp.DeletedAt = &now
		}
		bus.Publish(events.Event{Type: protocol.EventCommentUpdated, WorkspaceID: testWorkspaceID,
			Payload: map[string]any{"comment": resp}})
	}

	kept := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" still asked?")
	removed := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" deleted question?")
	tombstoned := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" deleted with replies?")
	dropped := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" mention edited out?")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 4 || mentionRows() != 4 {
		t.Fatalf("setup: open=%d rows=%d, want 4 and 4", open, mentionRows())
	}

	edited(kept, mentionOf(stephane)+" still asked, reworded?", false)
	if mentionRows() != 4 {
		t.Fatalf("edit keeping the mention: rows=%d, want 4", mentionRows())
	}
	bus.Publish(events.Event{Type: protocol.EventCommentDeleted, WorkspaceID: testWorkspaceID,
		Payload: map[string]any{"comment_id": removed, "issue_id": issueID}})
	edited(tombstoned, "", true)
	edited(dropped, "No question any more.", false)

	open, _, _, _ := requestRows(t, issueID, stephane)
	var keptRows int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item
		WHERE recipient_id = $1 AND details->>'comment_id' = $2`, stephane, kept).Scan(&keptRows); err != nil {
		t.Fatal(err)
	}
	if open != 1 || mentionRows() != 1 || keptRows != 1 {
		t.Fatalf("after delete, tombstone and edit: open=%d rows=%d kept=%d, want 1, 1, 1", open, mentionRows(), keptRows)
	}
}
