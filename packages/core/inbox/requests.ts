import type { InboxItem } from "../types";

/**
 * Whether the row waits for the viewer's answer. An open request stays in the
 * inbox until it is answered or closed: reading it does not end it, and no
 * archive touches it.
 */
export function isOpenRequest(item: Partial<Pick<InboxItem, "request_state">>): boolean {
  return item.request_state === "open";
}

/**
 * Whether the notification is a row of its own rather than one of its issue's
 * group: an open request, so a second question on the issue is a second row,
 * and an answered one, so a later update does not hide the answer. Two
 * questions in one comment are still one notification, so one row.
 */
export function ownsInboxRow(item: Partial<Pick<InboxItem, "request_state">>): boolean {
  return item.request_state === "open" || item.request_state === "answered";
}

/** Which part of the live Inbox a list shows: open requests, or every other row. */
export type InboxSplit = "requests" | "updates";

export function matchesInboxSplit(item: Pick<InboxItem, "request_state">, split: InboxSplit): boolean {
  return isOpenRequest(item) === (split === "requests");
}
