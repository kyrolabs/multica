package inbox

import "encoding/json"

// ActionableOnlyPref is opt-in; absent or "muted" keeps the default subscription rules.
const ActionableOnlyPref = "actionable_only"

// Actionable admits only requests for this member, regardless of issue
// ownership or subscription tier. doc_mentioned is only written for direct
// member mentions; issue_assigned is only delivered to the new assignee.
func Actionable(notifType string, details []byte) bool {
	switch notifType {
	case "issue_assigned", "doc_mentioned", "app_action_requested", "app_action_reminder", "app_connect_requested":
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

// MutedNotification keeps broadcast mentions independent from direct mentions.
func MutedNotification(prefs map[string]string, notifType string, details []byte) bool {
	if notifType == "mentioned" {
		var d struct {
			MentionVia string `json:"mention_via"`
		}
		if json.Unmarshal(details, &d) == nil && d.MentionVia == MentionViaAll {
			return preferenceValue(prefs, "broadcast_mentions") == "muted"
		}
	}
	return Muted(prefs, notifType)
}
