package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestNotification_ActionableOnlyAgentCommentAndDirectMention(t *testing.T) {
	q := db.New(testPool)
	bus := newNotificationBus(t, q)
	email := "actionable-follower@multica.ai"
	member := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	// Delegated subscriptions suppress reports even without the opt-in.
	addTestSubscriber(t, issueID, "member", member, "delegated")

	agent := workspaceFixture(t).Agent(t, "Reporter", "")
	publishFrom := func(content, actorType, actorID string) {
		bus.Publish(events.Event{
			Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: actorType, ActorID: actorID,
			Payload: map[string]any{
				"comment":     handler.CommentResponse{ID: "00000000-0000-0000-0000-000000000000", IssueID: issueID, AuthorType: actorType, AuthorID: actorID, Content: content, Type: "comment"},
				"issue_title": "Actionable inbox test", "issue_status": "in_review",
			},
		})
	}
	publish := func(content string) { publishFrom(content, "agent", agent) }
	publish("The report is ready.")
	if got := len(inboxItemsForRecipient(t, q, member)); got != 0 {
		t.Fatalf("agent report created %d inbox rows", got)
	}
	setNotificationPref(t, member, inbox.ActionableOnlyPref, "all")
	publish("[@all](mention://all/all) report for everyone")
	if got := len(inboxItemsForRecipient(t, q, member)); got != 0 {
		t.Fatalf("@all created %d inbox rows", got)
	}
	publish("[@Reviewer](mention://member/" + member + ") approve this?")
	items := inboxItemsForRecipient(t, q, member)
	if len(items) != 1 || items[0].Type != "mentioned" {
		t.Fatalf("direct mention: got %v, want one mentioned row", items)
	}
	setNotificationPref(t, member, inbox.ActionableOnlyPref, "muted")
	publish("[@all](mention://all/all) report for everyone")
	items = inboxItemsForRecipient(t, q, member)
	var broadcasts int
	for _, item := range items {
		var details map[string]string
		if err := json.Unmarshal(item.Details, &details); err != nil {
			t.Fatal(err)
		}
		if item.Type == "mentioned" && details["mention_via"] == inbox.MentionViaAll {
			broadcasts++
		}
	}
	if len(items) != 2 || broadcasts != 1 {
		t.Fatalf("filter off: got %d items and %d broadcasts, want 2 and 1", len(items), broadcasts)
	}

	publish("[@Reviewer](mention://member/" + member + ") another question?")
	if got := len(inboxItemsForRecipient(t, q, member)); got != 3 {
		t.Fatalf("default direct mention: got %d rows, want 3", got)
	}
	publish("Another report.")
	if got := len(inboxItemsForRecipient(t, q, member)); got != 3 {
		t.Fatalf("default delegated report: got %d rows, want 3", got)
	}
	publishFrom("Can we ship Friday?", "member", testUserID)
	if got := len(inboxItemsForRecipient(t, q, member)); got != 4 {
		t.Fatalf("human reply: got %d rows, want 4", got)
	}
	setNotificationPref(t, member, "comments", "muted")
	publishFrom("Another human reply", "member", testUserID)
	if got := len(inboxItemsForRecipient(t, q, member)); got != 4 {
		t.Fatalf("muted human reply: got %d rows, want 4", got)
	}
}

func TestNotification_ProtectedNoticesAndAssignment(t *testing.T) {
	q := db.New(testPool)
	email := "protected-notices@multica.ai"
	member := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupInboxForIssue(t, issueID); cleanupTestIssue(t, issueID) })
	for _, kind := range []string{"issue_assigned", "app_action_requested", "app_action_reminder", "app_connect_requested", "autopilot_quota_exceeded", "app_tool_calls_quota_exceeded", "project_owner_joined"} {
		prefs := inbox.Preferences{member: {inbox.ActionableOnlyPref: "all", kind: "muted"}}
		n := issueNotification(events.Event{ActorType: "member", ActorID: testUserID}, "member", member, testWorkspaceID, issueID, "in_review", kind, "info", "Request", "", []byte("{}"), prefs)
		_, inserted, err := inbox.Deliver(context.Background(), q, nil, n)
		if err != nil || !inserted {
			t.Fatalf("%s: inserted=%v err=%v", kind, inserted, err)
		}
	}
	if got := len(inboxItemsForRecipient(t, q, member)); got != 7 {
		t.Fatalf("got %d protected/assignment rows, want 7", got)
	}
}
