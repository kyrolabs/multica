// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { InboxItem } from "../types";
import { groupInboxRows } from "./group";
import { inboxRowKey } from "./open-row";
import { isOpenRequest, matchesInboxSplit, ownsInboxRow } from "./requests";

describe("inbox requests", () => {
  it("lists only open requests on Needs you, and every other row on Updates", () => {
    for (const [state, requests] of [["open", true], ["answered", false], ["closed", false], [null, false], [undefined, false]] as const) {
      expect(isOpenRequest({ request_state: state })).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "requests")).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "updates")).toBe(!requests);
    }
  });
});

describe("rows of their own", () => {
  const row = (id: string, request_state: InboxItem["request_state"], created_at: string): InboxItem =>
    ({ id, issue_id: "issue-1", request_state, created_at, archived: false }) as InboxItem;

  it("lists each open request on an issue as its own row, and keeps an answer apart from later updates", () => {
    const groups = groupInboxRows([
      row("q1", "open", "2026-11-29T08:00:00Z"),
      row("q2", "open", "2026-11-29T09:00:00Z"),
      row("answered", "answered", "2026-11-29T07:00:00Z"),
      row("thanks", null, "2026-11-29T10:00:00Z"),
      row("report", null, "2026-11-29T06:00:00Z"),
    ]);
    expect(groups.map((group) => group.map((item) => item.id))).toEqual([["q1"], ["q2"], ["answered"], ["thanks", "report"]]);
    expect(inboxRowKey(row("q1", "open", ""))).toBe("q1");
    expect(inboxRowKey(row("closed", "closed", ""))).toBe("issue-1");
    expect(ownsInboxRow({ request_state: "answered" })).toBe(true);
  });
});
