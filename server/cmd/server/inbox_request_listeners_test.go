package main

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func newInboxRequestBus(t *testing.T, queries *db.Queries) *events.Bus {
	t.Helper()
	bus := newNotificationBus(t, queries)
	registerInboxRequestListeners(bus, queries)
	return bus
}

// insertRequestComment writes a comment and publishes it as the HTTP handler
// does, returning its id.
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
		Payload: map[string]any{"comment": resp, "issue_title": "request test", "issue_status": "todo"},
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

func TestInboxRequest_ReplyInThreadAnswersAndThanksDoesNotReopen(t *testing.T) {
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

	// A comment of his outside the thread does not answer it.
	insertRequestComment(t, bus, issueID, "member", stephane, "", "unrelated note")
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("a comment outside the thread closed the request")
	}

	insertRequestComment(t, bus, issueID, "member", stephane, question, "Approved")
	open, answered, _, answer := requestRows(t, issueID, stephane)
	if open != 0 || answered != 1 || answer != "Approved" {
		t.Fatalf("after his reply: open=%d answered=%d answer=%q", open, answered, answer)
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

// The note "Close without answer" leaves answers no other request in its
// thread, and a plain comment never answers a mention made in the description.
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
			"comment":                        handler.CommentResponse{ID: noteID, IssueID: issueID, AuthorType: "member", AuthorID: stephane, Content: "Closed without an answer.", ParentID: &question},
			handler.InboxCloseNotePayloadKey: true,
		},
	})
	insertRequestComment(t, bus, issueID, "member", stephane, "", "a plain comment on the issue")
	if open, answered, _, _ := requestRows(t, issueID, stephane); open != 3 || answered != 0 {
		t.Fatalf("open=%d answered=%d, want all 3 still open", open, answered)
	}
}

// A mention in the description carries the paragraph that asks, so its row
// shows the question rather than only "Mentioned".
func TestInboxRequest_DescriptionMentionCarriesItsParagraph(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "request-description@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	question := mentionOf(stephane) + " can you pick the launch date?"
	description := "Background on the launch.\n\n" + question
	member := "member"
	bus.Publish(events.Event{
		Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
		Payload: map[string]any{
			"issue":               handler.IssueResponse{ID: issueID, WorkspaceID: testWorkspaceID, Title: "request test", Status: "todo", Description: &description, AssigneeType: &member},
			"description_changed": true,
		},
	})
	var body, state string
	if err := testPool.QueryRow(context.Background(), `
		SELECT COALESCE(body, ''), COALESCE(request_state, '') FROM inbox_item
		WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned'`, issueID, stephane).Scan(&body, &state); err != nil {
		t.Fatal(err)
	}
	if body != question || state != "open" {
		t.Fatalf("body=%q state=%q, want the asking paragraph and an open request", body, state)
	}
}
