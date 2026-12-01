"use client";

import { useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { inboxKeys, inboxListOptions, issueDecisionsOptions } from "@multica/core/inbox/queries";
import { isOpenRequest } from "@multica/core/inbox/requests";
import { useAnswerIssueDecision, useCloseInboxRequest } from "@multica/core/inbox/mutations";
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
 * "Needs your answer", pinned above an issue opened from the Inbox, for the
 * open request the Inbox has selected: its question, who asked and when. A
 * mention's reply box posts in its thread (on the issue, for a mention in the
 * description) and is recorded as this request's answer; "Close without
 * answer" closes it and leaves a note there. Renders nothing once the request
 * is no longer open. A structured decision asked by that comment shows its
 * options as buttons, the asker's pick marked; choosing one posts it as the
 * reply. `onDone` runs once the server confirmed an answer, close or snooze
 * from the card and the Inbox list was read again, so the Inbox can open the
 * next row still waiting; a failed write keeps the question on screen.
 */
export function InboxRequestCards({ wsId, item, onDone }: { wsId: string; item: InboxItem; onDone?: () => void }) {
  const { data = NO_ITEMS } = useQuery(inboxListOptions(wsId));
  // The live row, so the card leaves as soon as the request is answered or closed.
  const current = data.find((other) => other.id === item.id) ?? item;
  if (!current.issue_id || current.archived || !isOpenRequest(current)) return null;
  return (
    // Keyed by request: a draft typed for one question never goes to another.
    <InboxRequestCard key={current.id} item={current} issueId={current.issue_id} onDone={onDone} />
  );
}

const NO_ITEMS: InboxItem[] = [];

function InboxRequestCard({ item, issueId, onDone }: { item: InboxItem; issueId: string; onDone?: () => void }) {
  const { t } = useT("inbox");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const [reply, setReply] = useState("");
  const [snoozeOpen, setSnoozeOpen] = useState(false);
  const createComment = useCreateComment(issueId);
  const closeRequest = useCloseInboxRequest();
  const { snooze } = useInboxSnooze();
  const qc = useQueryClient();
  const isMention = item.type === "mentioned";
  // A mention in a comment is answered in its thread; one in the issue
  // description has none, so its reply is a comment on the issue.
  const threadId = isMention ? (item.details?.comment_id ?? undefined) : undefined;
  const asker =
    item.actor_type && item.actor_type !== "system" && item.actor_id ? getActorName(item.actor_type, item.actor_id) : null;
  const { data: decisions } = useQuery({ ...issueDecisionsOptions(item.workspace_id, issueId), enabled: !!threadId });
  // Only the member asked gets the buttons; another member mentioned in the
  // same comment has a plain mention.
  const decision = threadId
    ? decisions?.find((d) => d.comment_id === threadId && d.recipient_id === item.recipient_id && d.state === "open")
    : undefined;
  const answerDecision = useAnswerIssueDecision();
  const requestQuestion = useRequestQuestion(item, issueId) || t(($) => $.request.assigned);
  const question = decision?.question ?? requestQuestion;
  const replyLabel = threadId ? t(($) => $.request.reply_placeholder) : t(($) => $.request.reply_issue_placeholder);
  const busy = createComment.isPending || closeRequest.isPending || answerDecision.isPending;
  // The page checks that the reader is still on this request before moving on.
  const settle = () => qc.invalidateQueries({ queryKey: inboxKeys.list(item.workspace_id) }).then(() => onDone?.());

  // One key per draft, so retrying a send that may have reached the server
  // returns the comment already written instead of posting it twice.
  const attempt = useRef<{ content: string; key: string } | null>(null);
  const send = () => {
    const content = reply.trim();
    if (!content || busy) return;
    if (attempt.current?.content !== content) attempt.current = { content, key: crypto.randomUUID() };
    // A normal comment, so the reply reaches the thread and its agents like
    // any other; the server records it as this request's answer with it.
    createComment
      .mutateAsync({ content, parentId: threadId, inboxRequestId: item.id, idempotencyKey: attempt.current.key })
      .then(() => {
        attempt.current = null;
        setReply("");
        return settle();
      })
      .catch((err: unknown) =>
        toast.error(err instanceof Error && err.message ? err.message : t(($) => $.request.reply_failed)),
      );
  };
  const choose = (option: number) => {
    if (!decision || busy) return;
    answerDecision
      .mutateAsync({ issueId, decisionId: decision.id, option })
      .then(settle)
      .catch((err: unknown) =>
        toast.error(err instanceof Error && err.message ? err.message : t(($) => $.request.answer_failed)),
      );
  };
  const close = () =>
    closeRequest.mutateAsync(item.id).then(
      () => {
        toast.success(t(($) => $.request.closed));
        return settle();
      },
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
      {/* The card is pinned, so a long question scrolls inside it rather than taking the screen. */}
      <p className="mt-2 max-h-32 overflow-y-auto whitespace-pre-line text-body text-foreground md:max-h-48">{question}</p>
      {decision && decision.options.length > 0 && (
        <div role="group" aria-label={t(($) => $.request.options)} className="mt-3 flex flex-wrap gap-2">
          {decision.options.map((option, index) => {
            const picked = decision.pick === index + 1;
            return (
              <Button
                key={index}
                type="button"
                size="sm"
                variant={picked ? "default" : "outline"}
                disabled={busy}
                aria-busy={answerDecision.isPending && answerDecision.variables?.option === index + 1}
                onClick={() => choose(index + 1)}
                className="h-auto min-h-8 max-w-full whitespace-normal text-left"
              >
                {option}
                {picked && <span className="text-caption opacity-80"> · {t(($) => $.request.pick)}</span>}
              </Button>
            );
          })}
        </div>
      )}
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
          onSnooze={(until) => {
            void snooze(item, until).then((snoozed) => (snoozed ? settle() : undefined));
          }}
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
 * What the request asks, as plain text: the question in the mention's comment
 * as it reads now (the row keeps the text it arrived with) or in the issue
 * description (`askedQuestion`), or the app request's summary.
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
    return stripMentionMarkdown(askedQuestion(comment?.content ?? item.body ?? "", item.recipient_id)).trim();
  }
  return stripMentionMarkdown(askedQuestion(issue?.description || item.body || "", item.recipient_id)).trim();
}

const QUESTION_MARK = /\?(?=[\s"'*_)\]]|$)|？/;
const LIST_LINE = /^\s*(?:[-*+]|\d+[.)])\s/;
const MENTION_LINK = /\[[^\]]*\]\(mention:\/\/[^)]*\)/g;
const ADDRESSED = /\(mention:\/\/(?:member|agent)\//;

/**
 * The asker's question in a comment or description, not the whole text. The
 * recipient's own ask comes first: the paragraphs that name them and ask
 * something (a "?" ending a sentence, not one in a link, or "？"). Else, around
 * a mention of them that stands on its own line: that mention, the paragraph
 * before it when it asks something and names no one else, and the paragraph
 * after it; a mention with neither is passed over. Else the
 * paragraphs that name them. Only text that names them nowhere falls back to
 * the paragraphs that ask something. A list right after a kept paragraph is
 * kept with it, as the options of "Reply 1 or 2". Text that matches none of
 * these is returned whole.
 */
export function askedQuestion(content: string, recipientId: string): string {
  const paragraphs = content.split(/\n\s*\n/).map((block) => block.trim()).filter(Boolean);
  if (paragraphs.length <= 1) return content.trim();
  const asks = (block: string) => QUESTION_MARK.test(block);
  const names = (block: string) => block.includes(`mention://member/${recipientId})`);
  const onlyMention = (block: string) => block.replace(MENTION_LINK, "").replace(/[\s:,.-]/g, "") === "";
  const indexes = (test: (block: string) => boolean) => paragraphs.flatMap((block, index) => (test(block) ? [index] : []));
  let picked = indexes((block) => names(block) && !onlyMention(block) && asks(block));
  if (picked.length === 0) {
    // The ask above a standalone mention, unless it is addressed to someone else.
    const asksAbove = (index: number) => {
      const above = paragraphs[index - 1];
      return !!above && asks(above) && (names(above) || !ADDRESSED.test(above));
    };
    picked = indexes((block) => names(block) && onlyMention(block)).flatMap((index) => {
      const around = [...(asksAbove(index) ? [index - 1] : []), ...(index + 1 < paragraphs.length ? [index + 1] : [])];
      return around.length > 0 ? [...around, index] : [];
    });
  }
  if (picked.length === 0) picked = indexes((block) => names(block) && !onlyMention(block));
  if (picked.length === 0 && !paragraphs.some(names)) picked = indexes(asks);
  if (picked.length === 0) return content.trim();
  const keep = new Set<number>();
  for (const index of picked) {
    keep.add(index);
    for (let next = index + 1; next < paragraphs.length && paragraphs[next]!.split("\n").every((line) => LIST_LINE.test(line)); next++) {
      keep.add(next);
    }
  }
  return [...keep].sort((a, b) => a - b).map((index) => paragraphs[index]).join("\n\n");
}
