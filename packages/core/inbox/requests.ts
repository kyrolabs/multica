import type { InboxItem } from "../types";

/**
 * Whether the row waits for the viewer's answer. An open request stays in the
 * inbox until it is answered or closed: reading it does not end it, and no
 * archive touches it.
 */
export function isOpenRequest(item: Pick<InboxItem, "request_state">): boolean {
  return item.request_state === "open";
}
