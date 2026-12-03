import type { CalendarLayout } from "@multica/core/issues/stores/view-store";
import { dateOnlyToUTCDate } from "@multica/core/issues/date";
import { issueStatusCategory } from "@multica/core/issues";
import type { Issue, IssueTableFilterNode, IssueTableFilters } from "@multica/core/types";

// Issue dates are calendar days ("YYYY-MM-DD"). Every Date here is UTC
// midnight of a day, so day arithmetic never shifts with the viewer's timezone.

const MS_PER_DAY = 24 * 60 * 60 * 1000;

export function addDays(day: Date, days: number): Date {
  return new Date(day.getTime() + days * MS_PER_DAY);
}

function daysBetween(a: Date, b: Date): number {
  return Math.round((b.getTime() - a.getTime()) / MS_PER_DAY);
}

/** Weeks start on Monday, as on the Gantt axis. */
function startOfWeek(day: Date): Date {
  return addDays(day, -((day.getUTCDay() + 6) % 7));
}

/** The visible days of the period that contains `anchor`, one array per week row. */
export function calendarWeeks(layout: CalendarLayout, anchor: Date): Date[][] {
  if (layout === "day") return [[anchor]];
  const weekOf = (start: Date) => Array.from({ length: 7 }, (_, i) => addDays(start, i));
  if (layout === "week") return [weekOf(startOfWeek(anchor))];
  const year = anchor.getUTCFullYear();
  const month = anchor.getUTCMonth();
  const lastDay = new Date(Date.UTC(year, month + 1, 0));
  const weeks: Date[][] = [];
  for (
    let start = startOfWeek(new Date(Date.UTC(year, month, 1)));
    start.getTime() <= lastDay.getTime();
    start = addDays(start, 7)
  ) {
    weeks.push(weekOf(start));
  }
  return weeks;
}

/** The anchor of the previous (`-1`) or next (`1`) period. */
export function shiftAnchor(layout: CalendarLayout, anchor: Date, step: -1 | 1): Date {
  if (layout === "month") {
    return new Date(Date.UTC(anchor.getUTCFullYear(), anchor.getUTCMonth() + step, 1));
  }
  return addDays(anchor, step * (layout === "week" ? 7 : 1));
}

/** Status keys the view's status filter selects ("is", not "is not"), flat or advanced. */
function selectedStatuses(filters: IssueTableFilters): Set<string> {
  const keys = new Set<string>();
  if (!filters.negate?.includes("statuses")) filters.statuses?.forEach((s) => keys.add(s));
  const walk = (node: IssueTableFilterNode) => {
    if ("children" in node) node.children.forEach(walk);
    else if (node.field === "statuses" && !node.negate) node.values.forEach((v) => keys.add(String(v)));
  };
  if (filters.advanced) walk(filters.advanced);
  return keys;
}

/**
 * Done and cancelled issues are finished, not planned work, so the calendar
 * hides them unless the status filter selects their status.
 */
export function calendarVisibleIssues(issues: Issue[], filters: IssueTableFilters): Issue[] {
  const selected = selectedStatuses(filters);
  return issues.filter((issue) => {
    const category = issueStatusCategory(issue);
    return (category !== "done" && category !== "closed") || selected.has(issue.status);
  });
}

export interface IssueSpan {
  issue: Issue;
  start: Date;
  end: Date;
}

/**
 * The days an issue covers: start to due, or the one day it has. Null when it
 * has no date. Inverted dates (start after due) are drawn from min to max.
 */
export function issueSpan(issue: Issue): IssueSpan | null {
  const start = dateOnlyToUTCDate(issue.start_date);
  const due = dateOnlyToUTCDate(issue.due_date);
  const a = start ?? due;
  const b = due ?? start;
  if (!a || !b) return null;
  return a.getTime() <= b.getTime()
    ? { issue, start: a, end: b }
    : { issue, start: b, end: a };
}

export interface WeekSegment {
  issue: Issue;
  /** Column of the first and last covered day in this row, 0-based. */
  startCol: number;
  endCol: number;
  /** Row inside the week, so overlapping segments never share one. */
  lane: number;
  continuesBefore: boolean;
  continuesAfter: boolean;
}

/** The part of each span that falls in `days`, packed into the fewest lanes. */
export function weekSegments(spans: IssueSpan[], days: Date[]): WeekSegment[] {
  const first = days[0]!;
  const last = days[days.length - 1]!;
  const visible = spans
    .filter((span) => span.start.getTime() <= last.getTime() && span.end.getTime() >= first.getTime())
    .sort(
      (a, b) =>
        a.start.getTime() - b.start.getTime() ||
        b.end.getTime() - a.end.getTime() ||
        a.issue.number - b.issue.number,
    );
  const laneEnds: number[] = [];
  return visible.map((span) => {
    const startCol = Math.max(0, daysBetween(first, span.start));
    const endCol = Math.min(days.length - 1, daysBetween(first, span.end));
    let lane = laneEnds.findIndex((end) => end < startCol);
    if (lane === -1) lane = laneEnds.length;
    laneEnds[lane] = endCol;
    return {
      issue: span.issue,
      startCol,
      endCol,
      lane,
      continuesBefore: span.start.getTime() < first.getTime(),
      continuesAfter: span.end.getTime() > last.getTime(),
    };
  });
}
