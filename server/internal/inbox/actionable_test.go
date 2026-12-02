package inbox

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestActionable(t *testing.T) {
	for _, tc := range []struct {
		kind, details string
		want          bool
	}{
		{"mentioned", `{"mention_via":"member"}`, true},
		{"mentioned", `{"mention_via":"member","notice":"true"}`, true},
		{"mentioned", `{"mention_via":"all"}`, false},
		{"mentioned", `{"mention_via":"squad"}`, false},
		{"mentioned", `{}`, false}, {"mentioned", `invalid`, false},
		{"issue_assigned", `{}`, true}, {"doc_mentioned", `{}`, true},
		{"app_action_requested", `{}`, true}, {"app_action_reminder", `{}`, true}, {"app_connect_requested", `{}`, true},
		{"new_comment", `{}`, false}, {"status_changed", `{}`, false}, {"issue_created", `{}`, false}, {"unassigned", `{}`, false}, {"task_failed", `{}`, false},
	} {
		t.Run(tc.kind+tc.details, func(t *testing.T) {
			if got := Actionable(tc.kind, []byte(tc.details)); got != tc.want {
				t.Fatalf("Actionable(%q, %s) = %v, want %v", tc.kind, tc.details, got, tc.want)
			}
		})
	}
}

// A direct mention is a request unless its comment is a notice (KYRO-363).
func TestIsRequestNotice(t *testing.T) {
	for _, tc := range []struct {
		details string
		want    bool
	}{
		{`{"mention_via":"member"}`, true},
		{`{"mention_via":"member","notice":"true"}`, false},
		{`{"mention_via":"member","notice":"false"}`, true},
	} {
		if got := IsRequest("mentioned", []byte(tc.details)); got != tc.want {
			t.Errorf("IsRequest(mentioned, %s) = %v, want %v", tc.details, got, tc.want)
		}
	}
	for content, want := range map[string]bool{
		"KYRO-357: I send 1 test email now.\n\nNo reply needed.\n\n- To: contact": true,
		"@S information before the send.\n  no reply needed  ":                    true,
		"KYRO-357: I send 1 test email now. No reply needed. @S":                  false,
		`KYRO-57: start the campaign? Reply "1" or "2".`:                          false,
		`KYRO-363: keep the "No reply needed" marker? Reply "1" or "2".`:          false,
		"> KYRO-357: I send 1 test email now.\n> No reply needed.\n\nWhy twice?":  false,
		"```\nNo reply needed\n```\nIs this the marker?":                          false,
	} {
		if got := IsNoticeText(content); got != want {
			t.Errorf("IsNoticeText(%q) = %v, want %v", content, got, want)
		}
	}
}

func TestDeliverActionableOnlyCannotBeBypassed(t *testing.T) {
	recipient := util.MustParseUUID("11111111-1111-1111-1111-111111111111")
	for _, kind := range Types() {
		group, _ := Group(kind)
		if group == "" || Actionable(kind, []byte(`{}`)) {
			continue
		}
		for _, ignore := range []bool{false, true} {
			_, inserted, err := Deliver(context.Background(), nil, nil, Notification{
				Params:      db.CreateInboxItemParams{RecipientType: "member", RecipientID: recipient, Type: kind, Details: []byte(`{}`)},
				Preferences: Preferences{util.UUIDToString(recipient): {ActionableOnlyPref: "all"}}, IgnorePreferences: ignore,
			})
			if err != nil || inserted {
				t.Fatalf("%s ignore=%v: inserted=%v err=%v", kind, ignore, inserted, err)
			}
		}
	}
}
func TestNewNotificationSwitchesDropBeforeInsert(t *testing.T) {
	recipient := util.MustParseUUID("11111111-1111-1111-1111-111111111111")
	for _, kind := range []string{"unassigned", "assignee_changed", "issue_subscribed", "quick_create_done", "quick_create_failed", "quick_create_unconfirmed", "autopilot_paused", "children_done", "blockers_done"} {
		t.Run(kind, func(t *testing.T) {
			group, ok := Group(kind)
			if !ok || group != kind {
				t.Fatalf("%s has no independent preference group", kind)
			}
			_, inserted, err := Deliver(context.Background(), nil, nil, Notification{
				Params:      db.CreateInboxItemParams{RecipientType: "member", RecipientID: recipient, Type: kind},
				Preferences: Preferences{util.UUIDToString(recipient): {group: "muted"}},
			})
			if err != nil || inserted {
				t.Fatalf("muted %s: inserted=%v err=%v", kind, inserted, err)
			}
		})
	}
}

func TestBroadcastMentionSwitch(t *testing.T) {
	recipient := util.MustParseUUID("11111111-1111-1111-1111-111111111111")
	prefs := map[string]string{"broadcast_mentions": "muted"}
	if MutedNotification(map[string]string{"mentions": "muted", "broadcast_mentions": "all"}, "mentioned", []byte(`{"mention_via":"all"}`)) {
		t.Fatal("direct-mention switch silenced a broadcast")
	}
	if !MutedNotification(map[string]string{"mentions": "muted"}, "mentioned", []byte(`{"mention_via":"member"}`)) {
		t.Fatal("direct-mention switch did not silence a direct mention")
	}
	if MutedNotification(prefs, "mentioned", []byte(`{"mention_via":"member"}`)) {
		t.Fatal("broadcast switch silenced a direct mention")
	}
	_, inserted, err := Deliver(context.Background(), nil, nil, Notification{
		Params:      db.CreateInboxItemParams{RecipientType: "member", RecipientID: recipient, Type: "mentioned", Details: []byte(`{"mention_via":"all"}`)},
		Preferences: Preferences{util.UUIDToString(recipient): prefs},
	})
	if err != nil || inserted {
		t.Fatalf("muted broadcast: inserted=%v err=%v", inserted, err)
	}
}

func TestProtectedNotificationGroups(t *testing.T) {
	for _, kind := range []string{"app_action_requested", "app_action_reminder", "app_connect_requested", "autopilot_quota_exceeded", "app_tool_calls_quota_exceeded", "project_owner_joined"} {
		group, ok := Group(kind)
		if !ok || group != "" || Muted(map[string]string{kind: "muted", ActionableOnlyPref: "all"}, kind) {
			t.Fatalf("%s must bypass both mute and actionable-only filtering", kind)
		}
	}
}

func TestSplitPreferenceInheritance(t *testing.T) {
	for _, tc := range []struct{ kind, parent, key, details string }{
		{"mentioned", "mentions", "broadcast_mentions", `{"mention_via":"all"}`},
		{"unassigned", "assignments", "unassigned", `{}`},
		{"assignee_changed", "assignments", "assignee_changed", `{}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			prefs := map[string]string{tc.parent: "muted"}
			if !MutedNotification(prefs, tc.kind, []byte(tc.details)) {
				t.Fatal("upgrade lost stored mute")
			}
			if len(prefs) != 1 {
				t.Fatal("reading preferences must not write split keys")
			}
			prefs[tc.key] = "all"
			if MutedNotification(prefs, tc.kind, []byte(tc.details)) {
				t.Fatal("explicit all must override inherited mute")
			}
			prefs[tc.parent] = "all"
			prefs[tc.key] = "muted"
			if !MutedNotification(prefs, tc.kind, []byte(tc.details)) {
				t.Fatal("explicit mute must override inherited all")
			}
		})
	}
}
