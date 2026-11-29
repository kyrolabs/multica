import { inboxRowKey } from "@multica/core/inbox/open-row";
import { isOpenRequest } from "@multica/core/inbox/requests";
import { issueRouteRef, type IssueRouteRef, type WorkspacePaths } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { stripMentionMarkdown } from "../../issues/utils/strip-mention-markdown";
import { inboxTabHref, type InboxTab } from "./inbox-view";

function singleLine(value: string | null | undefined): string {
  return (value ?? "").replace(/\s+/g, " ").trim();
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

export function stripQuickCreatePrefix(title: string, identifier?: string): string {
  const normalized = singleLine(title);
  if (!normalized) return "";

  if (identifier) {
    const exactPrefix = new RegExp(
      `^Created\\s+${escapeRegExp(identifier)}:\\s*`,
      "i",
    );
    const withoutExactPrefix = normalized.replace(exactPrefix, "");
    if (withoutExactPrefix !== normalized) return withoutExactPrefix.trim();
  }

  return normalized.replace(/^Created\s+[A-Z][A-Z0-9]*-\d+:\s*/i, "").trim();
}

export function getInboxDisplayTitle(item: InboxItem): string {
  const details = item.details ?? {};

  if (item.type === "quick_create_done") {
    const cleanedTitle = stripQuickCreatePrefix(item.title, details.identifier);
    if (cleanedTitle) return cleanedTitle;

    const prompt = singleLine(details.original_prompt);
    if (prompt) return prompt;
  }

  if (isQuickCreateOutcome(item.type)) {
    const prompt = singleLine(details.original_prompt);
    if (prompt) return prompt;
  }

  return item.title;
}

/**
 * The two non-success quick-create outcomes. They share a row shape (original
 * prompt + recovery affordance) but must never share failure wording: the
 * unconfirmed outcome means we could not verify the result, not that it failed.
 */
export function isQuickCreateOutcome(type: InboxItem["type"]): boolean {
  return type === "quick_create_failed" || type === "quick_create_unconfirmed";
}

export function isAutopilotQuotaNotice(type: InboxItem["type"]): boolean {
  return type === "autopilot_quota_exceeded";
}

/**
 * Limit notices whose stored title is English fallback copy; the reader's
 * locale titles them from the type instead.
 */
export function isQuotaNotice(type: InboxItem["type"]): boolean {
  return type === "autopilot_quota_exceeded" || type === "app_tool_calls_quota_exceeded";
}

/**
 * The first non-blank line of a mention's comment, with mention links shown
 * as their names: what a mention row and its hover card show instead of the
 * word "Mentioned". Empty when the row carries no body.
 */
export function getInboxMentionLine(item: InboxItem): string {
  const line = (item.body ?? "").split("\n").find((l) => l.trim());
  return singleLine(line && stripMentionMarkdown(line));
}

/** The answer an answered request shows on its row, on one line; null otherwise. */
export function getInboxRequestAnswer(item: Pick<InboxItem, "request_state" | "request_answer">): string | null {
  if (item.request_state !== "answered") return null;
  return singleLine(item.request_answer ? stripMentionMarkdown(item.request_answer) : "") || null;
}

export function getQuickCreateOutcomeDetail(item: InboxItem): string {
  const details = item.details ?? {};
  return singleLine(details.error) || singleLine(item.body);
}

/**
 * Which row the detail pane renders while its selection lags the list's.
 *
 * The pane's key is deferred (`useDeferredValue`) so mounting the issue
 * detail runs at transition priority instead of blocking the click, which
 * means there is a window where the list highlight has already moved and the
 * pane has not. Normally the pane should keep showing the row it is still on
 * — that is the whole point, and it is what the progress bar is covering.
 *
 * The exception is a stale key that no longer resolves: archive advances the
 * selection to the neighbour and drops the actioned row in the same commit,
 * so there is nothing left to hold. Rendering the miss would blink the empty
 * state between the two issues, so that case jumps straight to the live
 * selection instead.
 */
export function resolveDetailItem(
  visibleItems: InboxItem[],
  selectedKey: string,
  detailKey: string,
): InboxItem | null {
  const byKey = (key: string) =>
    visibleItems.find((i) => (i.issue_id ?? i.id) === key) ?? null;
  const deferred = detailKey ? byKey(detailKey) : null;
  if (deferred) return deferred;
  // No stale row to hold: either the pane is empty (nothing selected yet) or
  // the row it was on is gone. Only the second case falls forward.
  if (!detailKey || detailKey === selectedKey) return null;
  return selectedKey ? byKey(selectedKey) : null;
}

/**
 * How a notification addresses its issue in a link: the identifier when the
 * server sent one, so the issue route opens without rewriting its URL (a
 * rewrite mounts the whole issue page again on web), else the UUID.
 */
export function inboxIssueRef(item: Pick<InboxItem, "issue_identifier">, issueId: string): IssueRouteRef {
  return issueRouteRef({ id: issueId, identifier: item.issue_identifier });
}

/**
 * Where a notification row leads: the Inbox page with it open, on `tab`. The
 * page lands on the comment or app request the notification is about, and
 * the issue's own page is one click away from there.
 */
// A live row opens on its own tab: an open request on "Needs you", any other row on "Updates".
export function inboxRowHref(
  p: WorkspacePaths,
  item: InboxItem,
  tab: InboxTab = isOpenRequest(item) || item.archived ? "inbox" : "updates",
): string {
  return inboxTabHref(p, tab, inboxRowKey(item));
}
