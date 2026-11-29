import type { NotificationPreferences } from "../types";

type PreferenceKey = keyof NotificationPreferences;
type PreferenceValues = Record<PreferenceKey, string | undefined>;

/**
 * The value each key means when it is missing. Every key the settings UI can
 * write must be listed, or its change is silently never sent. Must match the
 * server's defaults (`mutedByDefault` in server/internal/inbox/registry.go,
 * `autoArchiveOnByDefault` in server/internal/inbox/auto_archive.go).
 */
const PREFERENCE_DEFAULTS: { [K in PreferenceKey]-?: NonNullable<NotificationPreferences[K]> } = {
  broadcast_mentions: "all",
  unassigned: "all",
  assignee_changed: "all",
  actionable_only: "muted",
  issue_subscribed: "all",
  quick_create_done: "all",
  quick_create_failed: "all",
  quick_create_unconfirmed: "all",
  autopilot_paused: "all",
  children_done: "all",
  blockers_done: "all",
  assignments: "all",
  status_changes: "muted",
  comments: "all",
  squad_handoffs: "all",
  chat_replies: "all",
  mentions: "all",
  reactions: "all",
  updates: "all",
  new_issues: "all",
  agent_activity: "all",
  system_notifications: "all",
  auto_archive_completed: "all",
  auto_archive_on_agent_trigger: "all",
  auto_archive_on_comment: "muted",
  auto_archive_on_status: "muted",
  auto_archive_on_assignee: "muted",
  auto_archive_on_priority: "muted",
  auto_archive_on_project: "muted",
  auto_archive_on_dates: "muted",
  auto_archive_on_labels: "muted",
  others_issues: "key_updates",
};

// Split controls inherit the previous group until explicitly set.
const INHERITED_PREFERENCES: Partial<Record<PreferenceKey, PreferenceKey>> = {
  broadcast_mentions: "mentions",
  unassigned: "assignments",
  assignee_changed: "assignments",
};

const PREFERENCE_KEYS = Object.keys(PREFERENCE_DEFAULTS) as PreferenceKey[];

/** The effective value of a preference, filling in its default. */
export function notificationPreferenceValue<K extends PreferenceKey>(
  preferences: NotificationPreferences,
  key: K,
): NonNullable<NotificationPreferences[K]> {
  const inherited = INHERITED_PREFERENCES[key];
  return (preferences[key] ?? (inherited ? preferences[inherited] : undefined) ?? PREFERENCE_DEFAULTS[key]) as NonNullable<NotificationPreferences[K]>;
}

/** Set a value on a copy, dropping the key when it is the default. */
function withValue(
  preferences: NotificationPreferences,
  key: PreferenceKey,
  value: string,
): NotificationPreferences {
  const next = { ...preferences } as PreferenceValues;
  if (!INHERITED_PREFERENCES[key] && value === PREFERENCE_DEFAULTS[key]) {
    delete next[key];
  } else {
    next[key] = value;
  }
  return next as NotificationPreferences;
}

/**
 * Convert the full preference object produced by the settings UI into the
 * smallest atomic patch. Missing keys mean their default value.
 */
export function deriveNotificationPreferencePatch(
  previous: NotificationPreferences,
  next: NotificationPreferences,
): NotificationPreferences {
  const patch = {} as PreferenceValues;

  for (const key of PREFERENCE_KEYS) {
    // A parent toggle must not pin its still-inherited children.
    if (INHERITED_PREFERENCES[key] && previous[key] === next[key]) continue;
    const previousValue = notificationPreferenceValue(previous, key);
    const nextValue = notificationPreferenceValue(next, key);
    if (previousValue !== nextValue) {
      patch[key] = nextValue;
    }
  }

  return patch as NotificationPreferences;
}

/** Apply a preference patch while keeping default values sparse. */
export function applyNotificationPreferencePatch(
  current: NotificationPreferences,
  patch: NotificationPreferences,
): NotificationPreferences {
  let next = { ...current };

  for (const key of PREFERENCE_KEYS) {
    const value = patch[key];
    if (value !== undefined) {
      next = withValue(next, key, value);
    }
  }

  return next;
}

/**
 * Roll back only values that still match this mutation's optimistic patch.
 * A later toggle that touched the same key wins.
 */
export function rollbackNotificationPreferencePatch(
  current: NotificationPreferences,
  patch: NotificationPreferences,
  previous: NotificationPreferences,
): NotificationPreferences {
  let next = { ...current };

  for (const key of PREFERENCE_KEYS) {
    const patchedValue = patch[key];
    if (
      patchedValue === undefined ||
      notificationPreferenceValue(current, key) !== patchedValue
    ) {
      continue;
    }
    if (INHERITED_PREFERENCES[key] && previous[key] === undefined) {
      delete next[key];
    } else {
      next = withValue(next, key, notificationPreferenceValue(previous, key));
    }
  }

  return next;
}
