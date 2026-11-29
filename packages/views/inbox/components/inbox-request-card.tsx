"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { inboxListOptions } from "@multica/core/inbox/queries";
import { isOpenRequest } from "@multica/core/inbox/requests";
import { useAnswerInboxRequest, useCloseInboxRequest } from "@multica/core/inbox/mutations";
import { useCreateComment } from "@multica/core/issues/mutations";
import { issueDetailOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import type { InboxItem } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { useT } from "../../i18n";
import { stripMentionMarkdown } from "../../issues/utils/strip-mention-markdown";
import { InboxActorAvatar } from "./inbox-actor";
import { useTimeAgo } from "./inbox-list-item";
import { InboxSnoozeMenu } from "./inbox-snooze-menu";
import { useInboxSnooze } from "./use-inbox-snooze";

/**
 * "Needs your answer" above an issue opened from the Inbox, for the open
 * request the Inbox has selected: its full question, who asked and when. A
 * mention's reply box posts in its thread (on the issue, for a mention in the
 * description) and is recorded as this request's answer; "Close without
 * answer" closes it and leaves a note there. Renders nothing once the request
 * is no longer open.
 */
export function InboxRequestCards({ wsId, item }: { wsId: string; item: InboxItem }) {
  const { data = NO_ITEMS } = useQuery(inboxListOptions(wsId));
  // The live row, so the card leaves as soon as the request is answered or closed.
  const current = data.find((other) => other.id === item.id) ?? item;
  if (!current.issue_id || current.archived || !isOpenRequest(current)) return null;
  return (
    <div className="mb-6">
      <InboxRequestCard item={current} issueId={current.issue_id} />
    </div>
  );
}

const NO_ITEMS: InboxItem[] = [];

function InboxRequestCard({ item, issueId }: { item: InboxItem; issueId: string }) {
  const { t } = useT("inbox");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const [reply, setReply] = useState("");
  const [snoozeOpen, setSnoozeOpen] = useState(false);
  const createComment = useCreateComment(issueId);
  const closeRequest = useCloseInboxRequest();
  const { snooze } = useInboxSnooze();
  const answerRequest = useAnswerInboxRequest();
  const isMention = item.type === "mentioned";
  // A mention in a comment is answered in its thread; one in the issue
  // description has none, so its reply is a comment on the issue.
  const threadId = isMention ? (item.details?.comment_id ?? undefined) : undefined;
  const asker =
    item.actor_type && item.actor_type !== "system" && item.actor_id ? getActorName(item.actor_type, item.actor_id) : null;
  const question = useRequestQuestion(item, issueId) || t(($) => $.request.assigned);
  const replyLabel = threadId ? t(($) => $.request.reply_placeholder) : t(($) => $.request.reply_issue_placeholder);
  const busy = createComment.isPending || closeRequest.isPending || answerRequest.isPending;

  const send = () => {
    const content = reply.trim();
    if (!content || busy) return;
    // A normal comment, so the reply reaches the thread and its agents like
    // any other; then it is tied to this request as its answer.
    createComment
      .mutateAsync({ content, parentId: threadId })
      .then((comment) => {
        setReply("");
        return answerRequest.mutateAsync({ id: item.id, commentId: comment.id });
      })
      .catch((err: unknown) =>
        toast.error(err instanceof Error && err.message ? err.message : t(($) => $.request.reply_failed)),
      );
  };
  const close = () =>
    closeRequest.mutateAsync(item.id).then(
      () => toast.success(t(($) => $.request.closed)),
      (err: unknown) => toast.error(err instanceof Error && err.message ? err.message : t(($) => $.request.close_failed)),
    );

  return (
    <section
      aria-label={t(($) => $.request.title)}
      data-inbox-request={item.id}
      className="rounded-lg border border-brand/30 bg-brand/5 p-3"
    >
      <div className="flex items-center gap-2 text-caption text-muted-foreground">
        <InboxActorAvatar item={item} size="xs" />
        <span className="min-w-0 truncate">
          <span className="font-medium text-foreground">{t(($) => $.request.title)}</span>
          {asker && <> · {asker}</>}
          {" · "}
          <time dateTime={item.created_at}>{timeAgo(item.created_at)}</time>
        </span>
      </div>
      {/* A long question scrolls inside the card rather than pushing the issue away. */}
      <p className="mt-2 max-h-60 overflow-y-auto whitespace-pre-line text-body text-foreground">{question}</p>
      {isMention && (
        <Textarea
          value={reply}
          onChange={(event) => setReply(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
              event.preventDefault();
              send();
            }
          }}
          placeholder={replyLabel}
          aria-label={replyLabel}
          disabled={busy}
          className="mt-3 min-h-12 bg-background"
        />
      )}
      <div className="mt-2 flex flex-wrap items-center justify-end gap-1.5">
        <InboxSnoozeMenu
          open={snoozeOpen}
          onOpenChange={setSnoozeOpen}
          onSnooze={(until) => snooze(item, until)}
          trigger={
            <Button type="button" variant="ghost" size="sm" disabled={busy}>
              {t(($) => $.snooze.action)}
            </Button>
          }
        />
        <Button type="button" variant="outline" size="sm" disabled={busy} aria-busy={closeRequest.isPending} onClick={close}>
          {t(($) => $.request.close)}
        </Button>
        {isMention && (
          <Button
            type="button"
            size="sm"
            disabled={busy || !reply.trim()}
            aria-busy={createComment.isPending}
            onClick={send}
          >
            {t(($) => $.request.send)}
          </Button>
        )}
      </div>
    </section>
  );
}

/**
 * What the request asks, as plain text, in full: the mention's comment as it
 * reads now (the row keeps the text it arrived with), the paragraphs of the
 * description that mention the viewer, or the app request's summary.
 */
function useRequestQuestion(item: InboxItem, issueId: string): string {
  const mention = item.type === "mentioned";
  const commentId = mention ? item.details?.comment_id : undefined;
  const { data: timeline } = useQuery({ ...issueTimelineOptions(issueId), enabled: !!commentId });
  const { data: issue } = useQuery({ ...issueDetailOptions(item.workspace_id, issueId), enabled: mention && !commentId });
  if (item.type === "issue_assigned") return "";
  if (!mention) return stripMentionMarkdown(item.details?.summary || item.body || item.title).trim();
  if (commentId) {
    const comment = timeline?.find((entry) => entry.type === "comment" && entry.id === commentId);
    return stripMentionMarkdown(comment?.content ?? item.body ?? "").trim();
  }
  const description = issue?.description ?? "";
  const paragraphs = description.split(/\n\s*\n/).filter((block) => block.includes(item.recipient_id));
  return stripMentionMarkdown((paragraphs.length > 0 ? paragraphs.join("\n\n") : description) || item.body || "").trim();
}
