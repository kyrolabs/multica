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
	// No decision row is needed: the event names the recipient, so the fanout
	// skips them without reading the database (a failed read can no longer
	// deliver a second request).
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: id, IssueID: issueID, AuthorType: "member", AuthorID: testUserID, Content: content, Type: "comment"},
			"issue_title": "request test", "issue_status": "todo", handler.DecisionRecipientPayloadKey: stephane},
	})
	var rows int
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND recipient_id = $2`, issueID, stephane).Scan(&rows)
	if rows != 0 {
		t.Fatalf("the fanout wrote %d rows for the decision's recipient, want 0 (the ask writes it)", rows)
	}
}

// Decisions are settled in the replying comment's transaction, never by the
// listener: a thread reply or a resolved thread leaves a decision and its
// request open, while plain mentions in the same thread keep their rule.
func TestIssueDecision_ListenerLeavesDecisionsToTheReply(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-listener@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	question := insertRequestComment(t, bus, issueID, "agent", agentID, "", mentionOf(stephane)+" Decision: Which one?")
	decision := insertDecision(t, issueID, question, "agent", agentID, stephane)
	plain := insertRequestComment(t, bus, issueID, "agent", agentID, question, mentionOf(stephane)+" a plain question")

	insertRequestComment(t, bus, issueID, "member", stephane, question, "answering the plain one")
	if got, row := decisionStateOf(t, decision), requestStateFor(t, stephane, question); got != "open" || row != "open" {
		t.Fatalf("a thread reply moved the decision to %q, row %q; want both open", got, row)
	}
	if got := requestStateFor(t, stephane, plain); got != "answered" {
		t.Fatalf("plain mention = %q after his reply in its thread, want answered", got)
	}

	bus.Publish(events.Event{
		Type: protocol.EventCommentResolved, WorkspaceID: testWorkspaceID,
		Payload: map[string]any{"comment": handler.CommentResponse{ID: question, IssueID: issueID}},
	})
	if got, row := decisionStateOf(t, decision), requestStateFor(t, stephane, question); got != "open" || row != "open" {
		t.Fatalf("a resolved thread moved the decision to %q, row %q; want both open", got, row)
	}
}

// KYRO-338: a reply under the second plain mention in a thread answers that
// mention only; the first one, above it, stays open.
func TestIssueDecision_ReplyAnswersOnlyTheNearestPlainMention(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-plain-rule@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })

	first := insertRequestComment(t, bus, issueID, "member", testUserID, "", mentionOf(stephane)+" first?")
	second := insertRequestComment(t, bus, issueID, "member", testUserID, first, mentionOf(stephane)+" second?")
	insertRequestComment(t, bus, issueID, "member", stephane, second, "second is fine")
	if a, b := requestStateFor(t, stephane, first), requestStateFor(t, stephane, second); a != "open" || b != "answered" {
		t.Fatalf("plain mentions after a reply to the second: first=%q second=%q, want open/answered", a, b)
	}
}

// A second member mentioned in a decision's question has a plain mention: it
// keeps KYRO-90's thread rule, while the member asked keeps the decision.
func TestIssueDecision_AnotherMembersMentionKeepsTheThreadRule(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	asked, other := "decision-asked@multica.ai", "decision-other@multica.ai"
	stephane := createNotificationMember(t, asked)
	bob := createNotificationMember(t, other)
	t.Cleanup(func() { cleanupTestUser(t, asked); cleanupTestUser(t, other) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	question := insertRequestComment(t, bus, issueID, "agent", agentID, "",
		mentionOf(stephane)+" Decision: Ship it? "+mentionOf(bob)+" please check the copy.")
	decision := insertDecision(t, issueID, question, "agent", agentID, stephane)
	insertRequestComment(t, bus, issueID, "member", bob, question, "Copy is fine.")
	if got := requestStateFor(t, bob, question); got != "answered" {
		t.Fatalf("the other member's mention = %q after their reply, want answered", got)
	}
	if got := decisionStateOf(t, decision); got != "open" {
		t.Fatalf("the other member's reply moved the decision to %q", got)
	}
}

// A done issue withdraws its open decision and closes the decision's request.
func TestIssueDecision_DoneIssueWithdrawsTheDecision(t *testing.T) {
	queries := db.New(testPool)
	bus := newInboxRequestBus(t, queries)
	email := "decision-done-issue@multica.ai"
	stephane := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	agentID := uuid.NewString()

	question := insertRequestComment(t, bus, issueID, "agent", agentID, "", mentionOf(stephane)+" Decision: Ship it?")
	decision := insertDecision(t, issueID, question, "agent", agentID, stephane)
	if _, err := testPool.Exec(context.Background(), `UPDATE issue SET status = 'done' WHERE id = $1`, issueID); err != nil {
		t.Fatal(err)
	}
	publishIssueUpdate(bus, issueID, "done", testUserID, map[string]any{"status_changed": true})
	if got, row := decisionStateOf(t, decision), requestStateFor(t, stephane, question); got != "withdrawn" || row != "closed" {
		t.Fatalf("after done: decision=%q request=%q, want withdrawn and closed", got, row)
	}
}
