package inbox

import "encoding/json"

// ActionableOnlyPref is opt-in; absent or "muted" keeps the default subscription rules.
const ActionableOnlyPref = "actionable_only"

// Actionable admits only rows addressed to this member: requests, and notices
// that name them (namesRecipient), regardless of issue ownership or
// subscription tier, plus mentions in documents, which are direct but have no
// issue thread to answer in.
func Actionable(notifType string, details []byte) bool {
	return notifType == "doc_mentioned" || notifType == "app_action_reminder" || namesRecipient(notifType, details)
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
