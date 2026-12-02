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
 * Which notifications an archive leaves: open requests, and, while an issue
 * still has one, its answered and closed requests, which are its running list
 * of questions (KYRO-359). `items` is the live Inbox. Mirrors the server's
 * archive queries.
 */
export function inboxArchiveKeeps(items: readonly InboxItem[]): (item: InboxItem) => boolean {
  const asking = new Set(items.filter(isOpenRequest).map((item) => item.issue_id));
  return (item) => isOpenRequest(item) || (!!item.request_state && !!item.issue_id && asking.has(item.issue_id));
}

/** Which part of the live Inbox a list shows: open requests, or every other row. */
export type InboxSplit = "requests" | "updates";

export function matchesInboxSplit(item: Pick<InboxItem, "request_state">, split: InboxSplit): boolean {
  return isOpenRequest(item) === (split === "requests");
}

/**
 * The running list of questions behind an issue's "Needs you" row, oldest
 * first: its open requests, and the ones answered or closed since the list
 * began, so the list goes on until its last question closes (KYRO-359).
 * Empty when nothing on the issue is open. `items` is the live Inbox.
 */
export function inboxQuestionList(items: readonly InboxItem[], issueId: string): InboxItem[] {
  const requests = items.filter((item) => item.issue_id === issueId && !item.archived && !!item.request_state);
  const open = requests.filter(isOpenRequest);
  if (open.length === 0) return [];
  const time = (at: string | null | undefined) => (at ? new Date(at).getTime() : Number.NaN);
  // The list began with its oldest open question, or earlier, with a
  // question that was still open when a later one was asked.
  let start = Math.min(...open.map((item) => time(item.created_at)));
  for (let moved = true; moved; ) {
    moved = false;
    for (const item of requests) {
      if (time(item.request_closed_at) >= start && time(item.created_at) < start) {
        start = time(item.created_at);
        moved = true;
      }
    }
  }
  return requests
    .filter((item) => isOpenRequest(item) || time(item.request_closed_at) >= start)
    // Ids are time-ordered, so they order questions asked in the same second.
    .sort((a, b) => time(a.created_at) - time(b.created_at) || a.id.localeCompare(b.id));
}
