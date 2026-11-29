// Inbox event groups, by how the event reaches you. `system_notifications`
// is a sibling preference key but lives in its own section below.
export const INBOX_CATEGORIES = [
  { key: "direct", groups: ["assignments", "unassigned", "assignee_changed", "mentions", "broadcast_mentions", "reactions"] },
  { key: "issues", groups: ["status_changes", "comments", "updates", "issue_subscribed", "children_done", "blockers_done"] },
  { key: "projects", groups: ["new_issues"] },
  { key: "agents", groups: ["agent_activity", "quick_create_done", "quick_create_failed", "quick_create_unconfirmed", "autopilot_paused"] },
] as const;
