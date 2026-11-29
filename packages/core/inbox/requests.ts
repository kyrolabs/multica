import type { InboxItem } from "../types";

/**
 * Whether the row waits for the viewer's answer. An open request stays in the
 * inbox until it is answered or closed: reading it does not end it, and no
 * archive touches it.
 */
export function isOpenRequest(item: Pick<InboxItem, "request_state">): boolean {
  return item.request_state === "open";
}

/** Which part of the live Inbox a list shows: open requests, or every other row. */
export type InboxSplit = "requests" | "updates";

export function matchesInboxSplit(item: Pick<InboxItem, "request_state">, split: InboxSplit): boolean {
  return isOpenRequest(item) === (split === "requests");
}
