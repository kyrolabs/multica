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

	question := insertRequestComment(t, bus, issueID, "agent", agentID, "", mentionOf(stephane)+" **Decision:** Which one?\n\n1. A\n2. B")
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

	question := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" **Decision:** Which one?")
	decision := insertDecision(t, issueID, question, "member", testUserID, stephane)
	bus.Publish(events.Event{
		Type: protocol.EventCommentResolved, WorkspaceID: testWorkspaceID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: question, IssueID: issueID}},
	})
	if got := decisionStateOf(t, decision); got != "declined" {
		t.Fatalf("decision after the thread was resolved = %q, want declined", got)
	}
}
