// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Issue } from "@multica/core/types";
import { calendarVisibleIssues, calendarWeeks, issueSpan, shiftAnchor, weekSegments } from "./calendar-model";

const day = (iso: string) => new Date(`${iso}T00:00:00Z`);
const key = (d: Date) => d.toISOString().slice(0, 10);
const issue = (number: number, start_date: string | null, due_date: string | null) =>
  ({ id: `i${number}`, number, start_date, due_date }) as Issue;

describe("calendar model", () => {
  it("lays out a month as Monday-first weeks covering every day", () => {
    const weeks = calendarWeeks("month", day("2026-12-15"));
    expect(key(weeks[0]![0]!)).toBe("2026-11-30");
    expect(key(weeks.at(-1)![6]!)).toBe("2027-01-03");
    expect(weeks).toHaveLength(5);
  });

  it("gives the week and the day of the anchor", () => {
    expect(calendarWeeks("week", day("2026-12-03"))[0]!.map(key)).toEqual([
      "2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06",
    ]);
    expect(calendarWeeks("day", day("2026-12-03")).flat().map(key)).toEqual(["2026-12-03"]);
  });

  it("moves by one period", () => {
    expect(key(shiftAnchor("month", day("2026-01-31"), 1))).toBe("2026-02-01");
    expect(key(shiftAnchor("week", day("2026-12-03"), -1))).toBe("2026-11-26");
    expect(key(shiftAnchor("day", day("2026-12-31"), 1))).toBe("2027-01-01");
  });

  it("spans start to due, uses the one date, and skips undated issues", () => {
    const both = issueSpan(issue(1, "2026-12-01", "2026-12-04"))!;
    expect([key(both.start), key(both.end)]).toEqual(["2026-12-01", "2026-12-04"]);
    const dueOnly = issueSpan(issue(2, null, "2026-12-02"))!;
    expect([key(dueOnly.start), key(dueOnly.end)]).toEqual(["2026-12-02", "2026-12-02"]);
    const inverted = issueSpan(issue(3, "2026-12-09", "2026-12-07"))!;
    expect([key(inverted.start), key(inverted.end)]).toEqual(["2026-12-07", "2026-12-09"]);
    expect(issueSpan(issue(4, null, null))).toBeNull();
  });

  it("clips spans to the week and packs overlaps into separate lanes", () => {
    const week = calendarWeeks("week", day("2026-12-03"))[0]!;
    const spans = [
      issueSpan(issue(1, "2026-11-25", "2026-12-01"))!, // starts before the week
      issueSpan(issue(2, "2026-12-01", "2026-12-08"))!, // overlaps 1, runs past the week
      issueSpan(issue(3, null, "2026-12-03"))!, // fits in lane 0 after 1 ends
      issueSpan(issue(4, null, "2026-12-20"))!, // outside the week
    ];
    expect(weekSegments(spans, week)).toEqual([
      { issue: spans[0]!.issue, startCol: 0, endCol: 1, lane: 0, continuesBefore: true, continuesAfter: false },
      { issue: spans[1]!.issue, startCol: 1, endCol: 6, lane: 1, continuesBefore: false, continuesAfter: true },
      { issue: spans[2]!.issue, startCol: 3, endCol: 3, lane: 0, continuesBefore: false, continuesAfter: false },
    ]);
  });

  it("hides done and cancelled issues unless the status filter selects their status", () => {
    const withStatus = (id: string, status: string, status_category: string) =>
      ({ id, status, status_category }) as unknown as Issue;
    const issues = [
      withStatus("open", "todo", "unstarted"),
      withStatus("done", "done", "done"),
      withStatus("cancelled", "cancelled", "closed"),
      withStatus("shipped", "shipped", "done"), // custom done status
    ];
    const ids = (filters: Parameters<typeof calendarVisibleIssues>[1]) =>
      calendarVisibleIssues(issues, filters).map((i) => i.id);

    expect(ids({})).toEqual(["open"]);
    expect(ids({ statuses: ["done", "todo"] })).toEqual(["open", "done"]);
    expect(ids({ statuses: ["shipped"] })).toEqual(["open", "shipped"]);
    // "Status is not done" selects nothing closed.
    expect(ids({ statuses: ["done"], negate: ["statuses"] })).toEqual(["open"]);
    expect(
      ids({
        advanced: {
          match: "any",
          children: [{ field: "statuses", values: ["cancelled"] }],
        },
      }),
    ).toEqual(["open", "cancelled"]);
  });
});
