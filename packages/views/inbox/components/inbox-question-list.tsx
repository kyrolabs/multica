"use client";

import { isOpenRequest } from "@multica/core/inbox/requests";
import type { InboxItem } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { getInboxMentionLine, getInboxRequestAnswer } from "./inbox-display";

/**
 * The running list of questions under an open "Needs you" row, oldest first
 * (`inboxQuestionList`): what each one asked, and for the ones already
 * answered or closed, how they ended (KYRO-359). Display only: the row opens
 * the issue.
 */
export function InboxQuestionList({ questions, className }: { questions: readonly InboxItem[]; className?: string }) {
  const { t } = useT("inbox");
  return (
    <ol data-inbox-questions className={cn("flex flex-col gap-0.5 text-caption leading-4", className)}>
      {questions.map((question) => {
        const open = isOpenRequest(question);
        const answer = getInboxRequestAnswer(question);
        return (
          <li
            key={question.id}
            data-request-state={question.request_state}
            className={cn("flex min-w-0 items-center gap-1.5", open ? "text-muted-foreground" : "text-faint-foreground")}
          >
            <span className="min-w-0 flex-1 truncate">{getInboxMentionLine(question) || question.title}</span>
            {!open && (
              <span className="max-w-[45%] shrink-0 truncate">
                {answer ? t(($) => $.request.answered, { answer }) : t(($) => $.request.closed)}
              </span>
            )}
          </li>
        );
      })}
    </ol>
  );
}
