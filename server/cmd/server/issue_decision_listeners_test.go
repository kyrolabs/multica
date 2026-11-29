package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// insertDecision records a decision on the comment that asks it, as the ask
// endpoint does in the comment's transaction.
func insertDecision(t *testing.T, issueID, commentID, askerType, askerID, recipientID string) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue_decision (id, workspace_id, issue_id, comment_id, asker_type, asker_id, recipient_id, question, options)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, 'Which one?', ARRAY['A', 'B']) RETURNING id
	`, testWorkspaceID, issueID, commentID, askerType, askerID, recipientID).Scan(&id); err != nil {
		t.Fatalf("insert decision: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM issue_decision WHERE id = $1`, id) })
	return id
}

func decisionStateOf(t *testing.T, id string) string {
	t.Helper()
	var state string
	if err := testPool.QueryRow(context.Background(), `SELECT state FROM issue_decision WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// A free-text reply in the decision's thread answers the decision and its
// request; the agent's later comment brings neither back.
func TestIssueDecision_ReplyInThreadAnswersAndAgentCommentDoesNotReopen(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-reply@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	question := insertRequestComment(t, bus, issueID, "agent", agentID, "", mentionOf(stephane)+" Decision: Which one?\n\n1. A\n2. B")
	decision := insertDecision(t, issueID, question, "agent", agentID, stephane)
	if open, _, _, _ := requestRows(t, issueID, stephane); open != 1 {
		t.Fatalf("open requests after the ask = %d, want 1", open)
	}

	insertRequestComment(t, bus, issueID, "member", stephane, "", "unrelated note")
	if got := decisionStateOf(t, decision); got != "open" {
		t.Fatalf("a comment outside the thread moved the decision to %q", got)
	}

	insertRequestComment(t, bus, issueID, "member", stephane, question, "B, with a shorter title")
	if got := decisionStateOf(t, decision); got != "answered" {
		t.Fatalf("decision after his reply = %q, want answered", got)
	}
	insertRequestComment(t, bus, issueID, "agent", agentID, question, "Thanks, doing B.")
	open, answered, _, _ := requestRows(t, issueID, stephane)
	if got := decisionStateOf(t, decision); got != "answered" || open != 0 || answered != 1 {
		t.Fatalf("after the agent's thanks: decision=%q open=%d answered=%d", got, open, answered)
	}
}

func TestIssueDecision_ResolvedThreadDeclines(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-resolve@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	question := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" Decision: Which one?")
	decision := insertDecision(t, issueID, question, "member", testUserID, stephane)
	bus.Publish(events.Event{
		Type: protocol.EventCommentResolved, WorkspaceID: testWorkspaceID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: question, IssueID: issueID}},
	})
	if got := decisionStateOf(t, decision); got != "declined" {
		t.Fatalf("decision after the thread was resolved = %q, want declined", got)
	}
}

func requestStateFor(t *testing.T, recipientID, commentID string) string {
	t.Helper()
	var state *string
	if err := testPool.QueryRow(context.Background(), `SELECT request_state FROM inbox_item
		WHERE recipient_id = $1 AND type = 'mentioned' AND details->>'comment_id' = $2`, recipientID, commentID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state == nil {
		return ""
	}
	return *state
}

// Two decisions asked under one parent: a reply to the first answers only it,
// and a reply that answered its own request in its transaction (an option, or
// the card's reply box) answers nothing else.
func TestIssueDecision_ReplyAnswersOnlyItsOwnQuestion(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-siblings@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	parent := insertRequestComment(t, bus, issueID, "agent", agentID, "", "Two questions below.")
	first := insertRequestComment(t, bus, issueID, "agent", agentID, parent, mentionOf(stephane)+" Decision: First?")
	second := insertRequestComment(t, bus, issueID, "agent", agentID, parent, mentionOf(stephane)+" Decision: Second?")
	firstDecision := insertDecision(t, issueID, first, "agent", agentID, stephane)
	secondDecision := insertDecision(t, issueID, second, "agent", agentID, stephane)

	insertRequestComment(t, bus, issueID, "member", stephane, first, "A")
	if a, b := decisionStateOf(t, firstDecision), decisionStateOf(t, secondDecision); a != "answered" || b != "open" {
		t.Fatalf("decisions: first=%q second=%q, want answered and open", a, b)
	}
	if a, b := requestStateFor(t, stephane, first), requestStateFor(t, stephane, second); a != "answered" || b != "open" {
		t.Fatalf("requests: first=%q second=%q, want answered and open", a, b)
	}

	// An explicit answer to another request, posted in this thread, leaves the
	// second question alone.
	var id string
	if err := testPool.QueryRow(context.Background(), `INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id)
		VALUES ($1, $2, 'member', $3, 'C', 'comment', $4) RETURNING id`, issueID, testWorkspaceID, stephane, second).Scan(&id); err != nil {
		t.Fatal(err)
	}
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: stephane,
		Payload: map[string]any{
			"comment":     handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: "member", AuthorID: stephane, Content: "C", Type: "comment", ParentID: &second},
			"issue_title": "request test", "issue_status": "todo",
			handler.InboxRequestAnswerPayloadKey: true,
		},
	})
	if got := decisionStateOf(t, secondDecision); got != "open" {
		t.Fatalf("an explicit answer elsewhere moved the second decision to %q", got)
	}
}

// The ask writes the recipient's row with the decision, so the mention fanout
// of its comment adds neither a second mention row nor a new_comment row.
func TestIssueDecision_MentionFanoutSkipsTheRecipient(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-fanout@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	if _, err := testPool.Exec(context.Background(), `INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason) VALUES ($1, 'member', $2, 'manual') ON CONFLICT DO NOTHING`, issueID, stephane); err != nil {
		t.Fatal(err)
	}

	content := mentionOf(stephane) + " Decision: Ship?"
	var id string
	if err := testPool.QueryRow(context.Background(), `INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
		VALUES ($1, $2, 'member', $3, $4, 'comment') RETURNING id`, issueID, testWorkspaceID, testUserID, content).Scan(&id); err != nil {
		t.Fatal(err)
	}
	insertDecision(t, issueID, id, "member", testUserID, stephane)
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: "member", AuthorID: testUserID, Content: content, Type: "comment"},
			"issue_title": "request test", "issue_status": "todo"},
	})
	var rows int
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND recipient_id = $2`, issueID, stephane).Scan(&rows)
	if rows != 0 {
		t.Fatalf("the fanout wrote %d rows for the decision's recipient, want 0 (the ask writes it)", rows)
	}
}
