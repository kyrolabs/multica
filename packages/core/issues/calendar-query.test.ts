// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue, IssueTableQuerySpec, IssueTableRowsRequest } from "../types";

const listIssueTableRows = vi.fn();
vi.mock("../api", () => ({ api: { listIssueTableRows }, ApiError: class extends Error {} }));

const { fetchCalendarIssues } = await import("./queries");

const issue = (id: string, start_date: string | null, due_date: string | null) =>
  ({ id, start_date, due_date }) as Issue;

const query: IssueTableQuerySpec = {
  scope: { kind: "workspace" },
  filters: { statuses: ["todo"] },
  sort: { field: "position", direction: "asc" },
};

describe("fetchCalendarIssues", () => {
  beforeEach(() => {
    listIssueTableRows.mockReset();
  });

  it("returns the union of start- and due-dated issues and stops at the first undated row", async () => {
    // Server order for each date sort: dated rows first, NULLS LAST.
    const byField: Record<string, Issue[][]> = {
      start_date: [[issue("a", "2026-12-01", null), issue("b", "2026-12-02", "2026-12-05")], [issue("c", null, "2026-12-03")]],
      due_date: [[issue("c", null, "2026-12-03"), issue("b", "2026-12-02", "2026-12-05"), issue("z", null, null)]],
    };
    listIssueTableRows.mockImplementation(async (req: IssueTableRowsRequest) => {
      const pages = byField[req.query.sort.field]!;
      const index = req.page?.cursor ? Number(req.page.cursor) : 0;
      return {
        rows: pages[index]!.map((i) => ({ issue: i, direct_child_count: 0 })),
        next_cursor: index + 1 < pages.length ? String(index + 1) : null,
      };
    });

    const result = await fetchCalendarIssues(query);

    expect(result.map((i) => i.id).sort()).toEqual(["a", "b", "c"]);
    // Filters pass through unchanged; only the sort is replaced.
    for (const [req] of listIssueTableRows.mock.calls as [IssueTableRowsRequest][]) {
      expect(req.query.filters).toEqual(query.filters);
    }
    // The start_date scan stopped on page 2 at the undated row.
    expect(listIssueTableRows).toHaveBeenCalledTimes(3);
  });
});
