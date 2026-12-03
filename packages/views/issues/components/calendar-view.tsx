"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import type { CalendarLayout } from "@multica/core/issues/stores/view-store";
import { issueCalendarOptions } from "@multica/core/issues/queries";
import { issueStatusCategory } from "@multica/core/issues";
import { dateOnlyToUTCDate, todayDateOnly } from "@multica/core/issues/date";
import type { Issue, IssueTableQuerySpec } from "@multica/core/types";
import { ChevronLeft, ChevronRight } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import {
  PEEK_TARGET_ATTR,
  useIsIssuePeeked,
  useIssuePeekActions,
  useIssuePeekLinkProps,
} from "../surface/peek-context";
import { IssueActionsContextMenu } from "../actions";
import { StatusIcon } from "./status-icon";
import { useLocale, useT } from "../../i18n";
import {
  calendarVisibleIssues,
  calendarWeeks,
  issueSpan,
  shiftAnchor,
  weekSegments,
  type IssueSpan,
} from "./calendar-model";

const LAYOUTS: CalendarLayout[] = ["month", "week", "day"];
const HOURS = Array.from({ length: 24 }, (_, h) => `${String(h).padStart(2, "0")}:00`);

function IssueChip({
  issue,
  continuesBefore = false,
  continuesAfter = false,
}: {
  issue: Issue;
  continuesBefore?: boolean;
  continuesAfter?: boolean;
}) {
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const { colorOf, iconOf } = useIssueStatuses(wsId);
  const peeked = useIsIssuePeeked(issue.id);
  const peekLinkProps = useIssuePeekLinkProps(issue);
  return (
    <IssueActionsContextMenu issue={issue}>
      <AppLink
        {...{ [PEEK_TARGET_ATTR]: issue.id }}
        href={p.issueDetail(issueRouteRef(issue))}
        newTabTitle={issue.identifier}
        title={`${issue.identifier} ${issue.title}`}
        className={cn(
          "flex h-6 min-w-0 items-center gap-1.5 border border-foreground/10 bg-surface px-1.5 text-caption hover:bg-accent",
          continuesBefore ? "rounded-l-none border-l-0" : "rounded-l-md",
          continuesAfter ? "rounded-r-none border-r-0" : "rounded-r-md",
          peeked && "bg-[color-mix(in_oklab,var(--brand)_10%,var(--surface))] border-brand/40",
        )}
        {...peekLinkProps}
      >
        <StatusIcon
          status={issue.status}
          color={colorOf(issue.status)}
          icon={iconOf(issue.status)}
          category={issueStatusCategory(issue) ?? undefined}
          className="h-3 w-3 shrink-0"
        />
        <span className="truncate">{issue.title}</span>
      </AppLink>
    </IssueActionsContextMenu>
  );
}

/** One week row: day numbers on top, then each issue as a bar over its days. */
function WeekRow({
  days,
  spans,
  today,
  month,
  tall,
}: {
  days: Date[];
  spans: IssueSpan[];
  today: Date;
  /** Days outside this month are dimmed (month layout only). */
  month: number | null;
  tall: boolean;
}) {
  const locale = useLocale();
  const segments = useMemo(() => weekSegments(spans, days), [spans, days]);
  return (
    <div className={cn("relative border-b", tall ? "min-h-full flex-1" : "min-h-28")}>
      <div className="absolute inset-0 grid grid-cols-7" aria-hidden="true">
        {days.map((day) => (
          <div key={day.getTime()} className="border-r last:border-r-0" />
        ))}
      </div>
      <div className="relative grid grid-cols-7 gap-y-1 pb-2">
        {days.map((day, col) => {
          const isToday = day.getTime() === today.getTime();
          return (
            <div
              key={day.getTime()}
              className="px-1.5 pt-1"
              style={{ gridColumn: col + 1, gridRow: 1 }}
            >
              <span
                className={cn(
                  "inline-flex h-6 min-w-6 items-center justify-center rounded-full px-1 text-caption tabular-nums",
                  isToday
                    ? "bg-brand font-medium text-white"
                    : month !== null && day.getUTCMonth() !== month
                      ? "text-muted-foreground/60"
                      : "text-muted-foreground",
                )}
              >
                {day.toLocaleDateString(locale, { day: "numeric", timeZone: "UTC" })}
              </span>
            </div>
          );
        })}
        {segments.map((segment) => (
          <div
            key={segment.issue.id}
            className={cn(
              "min-w-0",
              !segment.continuesBefore && "pl-1",
              !segment.continuesAfter && "pr-1",
            )}
            style={{
              gridColumn: `${segment.startCol + 1} / ${segment.endCol + 2}`,
              gridRow: segment.lane + 2,
            }}
          >
            <IssueChip
              issue={segment.issue}
              continuesBefore={segment.continuesBefore}
              continuesAfter={segment.continuesAfter}
            />
          </div>
        ))}
      </div>
    </div>
  );
}

function DayLayout({ day, spans }: { day: Date; spans: IssueSpan[] }) {
  const { t } = useT("issues");
  const allDay = spans.filter(
    (span) => span.start.getTime() <= day.getTime() && span.end.getTime() >= day.getTime(),
  );
  return (
    <div className="flex-1 min-h-0 overflow-auto">
      <div className="flex border-b">
        <div className="w-16 shrink-0 border-r px-2 py-1.5 text-micro text-muted-foreground">
          {t(($) => $.calendar.all_day)}
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-1 p-1.5">
          {allDay.map((span) => (
            <IssueChip key={span.issue.id} issue={span.issue} />
          ))}
        </div>
      </div>
      {HOURS.map((hour) => (
        <div key={hour} className="flex h-12 border-b last:border-b-0">
          <div className="w-16 shrink-0 border-r px-2 pt-1 text-micro text-muted-foreground tabular-nums">
            {hour}
          </div>
          <div className="flex-1" />
        </div>
      ))}
    </div>
  );
}

function periodLabel(layout: CalendarLayout, days: Date[][], anchor: Date, locale: string) {
  if (layout === "month") {
    return anchor.toLocaleDateString(locale, { month: "long", year: "numeric", timeZone: "UTC" });
  }
  if (layout === "day") {
    return anchor.toLocaleDateString(locale, {
      weekday: "long",
      day: "numeric",
      month: "long",
      year: "numeric",
      timeZone: "UTC",
    });
  }
  const week = days[0]!;
  return new Intl.DateTimeFormat(locale, {
    day: "numeric",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  }).formatRange(week[0]!, week[6]!);
}

/**
 * Scheduled issues on a month, week or day calendar. Reads the surface's
 * table query, so every filter of the view applies.
 */
export function CalendarView({ serverQuery }: { serverQuery: IssueTableQuerySpec }) {
  const { t } = useT("issues");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const storedLayout = useViewStore((s) => s.calendarLayout);
  const layout: CalendarLayout = LAYOUTS.includes(storedLayout) ? storedLayout : "month";
  const act = useViewStoreApi().getState();
  // Read on every render, so a view left open past midnight moves to the new day.
  const today = dateOnlyToUTCDate(todayDateOnly())!;
  const [anchor, setAnchor] = useState(today);

  const { data: issues, isError, refetch } = useQuery(issueCalendarOptions(wsId, serverQuery));
  const spans = useMemo(
    () =>
      calendarVisibleIssues(issues ?? [], serverQuery.filters).flatMap(
        (issue) => issueSpan(issue) ?? [],
      ),
    [issues, serverQuery.filters],
  );
  const weeks = useMemo(() => calendarWeeks(layout, anchor), [layout, anchor]);

  // Side peek steps through the issues in date order.
  const peek = useIssuePeekActions();
  useEffect(() => {
    const ordered = [...spans].sort((a, b) => a.start.getTime() - b.start.getTime());
    peek?.publishColumns([ordered.map((span) => span.issue.id)]);
  }, [peek, spans]);
  useEffect(() => () => peek?.publishColumns(null), [peek]);

  return (
    <div className="flex flex-col flex-1 min-h-0">
      <div className="flex min-h-10 shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5">
        <div
          role="group"
          aria-label={t(($) => $.view.calendar)}
          className="inline-flex items-center rounded-md border border-foreground/10 p-0.5"
        >
          {LAYOUTS.map((value) => (
            <Button
              key={value}
              size="sm"
              variant={layout === value ? "secondary" : "ghost"}
              aria-pressed={layout === value}
              className={cn("h-6 px-2 text-caption", layout !== value && "text-muted-foreground")}
              onClick={() => act.setCalendarLayout(value)}
            >
              {t(($) => $.calendar[`layout_${value}`])}
            </Button>
          ))}
        </div>
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={t(($) => $.calendar.previous)}
          onClick={() => setAnchor(shiftAnchor(layout, anchor, -1))}
        >
          <ChevronLeft />
        </Button>
        <Button size="sm" variant="outline" className="h-7 text-caption" onClick={() => setAnchor(today)}>
          {t(($) => $.calendar.today)}
        </Button>
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={t(($) => $.calendar.next)}
          onClick={() => setAnchor(shiftAnchor(layout, anchor, 1))}
        >
          <ChevronRight />
        </Button>
        <h2 className="min-w-0 truncate text-body font-medium">{periodLabel(layout, weeks, anchor, locale)}</h2>
        {isError && (
          <>
            <div className="flex-1" />
            <span className="text-caption text-destructive">{t(($) => $.calendar.load_error)}</span>
            <Button size="sm" variant="outline" className="h-7 text-caption" onClick={() => refetch()}>
              {t(($) => $.status_catalog_error.retry)}
            </Button>
          </>
        )}
      </div>

      {layout === "day" ? (
        <DayLayout day={anchor} spans={spans} />
      ) : (
        <div className="flex flex-1 min-h-0 flex-col overflow-auto">
          <div className="sticky top-0 z-10 grid shrink-0 grid-cols-7 border-b bg-background">
            {weeks[0]!.map((day) => (
              <div
                key={day.getTime()}
                className="px-2 py-1.5 text-micro font-medium text-muted-foreground"
              >
                {day.toLocaleDateString(locale, { weekday: "short", timeZone: "UTC" })}
              </div>
            ))}
          </div>
          {weeks.map((days) => (
            <WeekRow
              key={days[0]!.getTime()}
              days={days}
              spans={spans}
              today={today}
              month={layout === "month" ? anchor.getUTCMonth() : null}
              tall={layout === "week"}
            />
          ))}
        </div>
      )}
    </div>
  );
}
