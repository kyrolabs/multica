package inbox

import (
	"encoding/json"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// MaxSnooze is how far ahead an issue can be snoozed.
const MaxSnooze = 366 * 24 * time.Hour

// Values of details.mention_via on a "mentioned" row: how the mention reached
// the recipient.
const (
	MentionViaMember = "member"
	// MentionViaSquad is no longer written: an @squad mention only triggers
	// the squad leader and does not notify squad members. It is kept because
	// existing inbox rows still carry this value.
	MentionViaSquad = "squad"
	MentionViaAll   = "all"
)

// Values of inbox_item.request_state.
const (
	RequestOpen     = "open"
	RequestAnswered = "answered"
	RequestClosed   = "closed"
)

// wakingTypes are the notifications besides requests that end a snooze
// early: each one asks the recipient to look again.
var wakingTypes = map[string]bool{
	"task_failed":         true,
	"app_action_reminder": true,
	"children_done":       true,
	"blockers_done":       true,
}

// IsRequest reports whether a row of this type waits for its recipient: a
// mention that names them (not @all or a squad), an app approval or connect
// request, or an issue assigned to them. issue_assigned is only delivered to
// the new assignee, so an issue assigned to their agent is not one. A request
// stays open until it is answered or closed (request.go), and no archive path
// touches it. A reminder repeats a request that is already open.
func IsRequest(notifType string, details []byte) bool {
	switch notifType {
	case "issue_assigned", "app_action_requested", "app_connect_requested":
		return true
	case "mentioned":
		var d struct {
			MentionVia string `json:"mention_via"`
		}
		return json.Unmarshal(details, &d) == nil && d.MentionVia == MentionViaMember
	default:
		return false
	}
}

// WakesSnooze reports whether a row of this type ends a snooze on its issue:
// a request, or another row that asks the recipient to look again.
// A mention without mention_via (written before it existed) wakes too.
func WakesSnooze(notifType string, details []byte) bool {
	if IsRequest(notifType, details) || wakingTypes[notifType] {
		return true
	}
	if notifType != "mentioned" {
		return false
	}
	var d struct {
		MentionVia string `json:"mention_via"`
	}
	_ = json.Unmarshal(details, &d)
	return d.MentionVia != MentionViaAll && d.MentionVia != MentionViaSquad
}

// IsSnoozed reports whether the row is out of the inbox at now.
func IsSnoozed(item db.InboxItem, now time.Time) bool {
	return item.SnoozedUntil.Valid && item.SnoozedUntil.Time.After(now)
}

// NewItemEventType names the event that announces a row Deliver wrote. A row that joined a snooze is announced as inbox:snoozed, so no
// client raises a banner and no channel pushes it.
func NewItemEventType(item db.InboxItem) string {
	if IsSnoozed(item, time.Now()) {
		return protocol.EventInboxSnoozed
	}
	return protocol.EventInboxNew
}
