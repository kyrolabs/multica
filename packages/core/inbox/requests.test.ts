// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { InboxItem } from "../types";
import { groupInboxRows } from "./group";
import { inboxRowKey } from "./open-row";
import { inboxArchiveKeeps, inboxQuestionList, isOpenRequest, matchesInboxSplit } from "./requests";

describe("inbox requests", () => {
  it("lists only open requests on Needs you, and every other row on Updates", () => {
    for (const [state, requests] of [["open", true], ["answered", false], ["closed", false], [null, false], [undefined, false]] as const) {
      expect(isOpenRequest({ request_state: state })).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "requests")).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "updates")).toBe(!requests);
    }
  });
});

describe("one row per issue (KYRO-359)", () => {
  const row = (
    id: string,
    request_state: InboxItem["request_state"],
    created_at: string,
    request_closed_at: string | null = null,
  ): InboxItem => ({ id, issue_id: "issue-1", request_state, created_at, request_closed_at, archived: false }) as InboxItem;
  const ids = (items: InboxItem[]) => items.map((item) => item.id);
  const needsYou = (items: InboxItem[]) => groupInboxRows(items.filter((item) => matchesInboxSplit(item, "requests")));

  it("keeps an issue's questions in one row and one running list until the last one closes", () => {
    const asked = [
      row("q1", "open", "2026-12-02T08:00:00Z"),
      row("q2", "open", "2026-12-02T09:00:00Z"),
      row("q3", "open", "2026-12-02T10:00:00Z"),
      row("update", null, "2026-12-02T11:00:00Z"),
    ];
    expect(needsYou(asked).map(ids)).toEqual([["q3", "q2", "q1"]]);
    expect(ids(inboxQuestionList(asked, "issue-1"))).toEqual(["q1", "q2", "q3"]);

    // Two answered: the row stays, with one open, and the list marks the answers.
    const twoAnswered = [
      row("q1", "answered", "2026-12-02T08:00:00Z", "2026-12-02T12:00:00Z"),
      row("q2", "answered", "2026-12-02T09:00:00Z", "2026-12-02T12:05:00Z"),
      row("q3", "open", "2026-12-02T10:00:00Z"),
      row("update", null, "2026-12-02T11:00:00Z"),
    ];
    expect(needsYou(twoAnswered).map(ids)).toEqual([["q3"]]);
    expect(inboxQuestionList(twoAnswered, "issue-1").map((item) => [item.id, item.request_state])).toEqual([
      ["q1", "answered"],
      ["q2", "answered"],
      ["q3", "open"],
    ]);
    // The answers join the issue's one Updates row.
    expect(groupInboxRows(twoAnswered.filter((item) => matchesInboxSplit(item, "updates"))).map(ids)).toEqual([
      ["update", "q2", "q1"],
    ]);

    // The last answer: the row leaves Needs you and the list ends.
    const allAnswered = twoAnswered.map((item) =>
      item.id === "q3" ? { ...item, request_state: "answered" as const, request_closed_at: "2026-12-02T12:10:00Z" } : item,
    );
    expect(needsYou(allAnswered)).toEqual([]);
    expect(inboxQuestionList(allAnswered, "issue-1")).toEqual([]);
    expect(inboxRowKey(row("q1", "open", ""))).toBe("issue-1");
  });

  it("orders questions asked in the same second by their time-ordered ids", () => {
    const items = [row("01b", "open", "2026-12-02T08:00:00Z"), row("01a", "open", "2026-12-02T08:00:00Z")];
    expect(ids(inboxQuestionList(items, "issue-1"))).toEqual(["01a", "01b"]);
  });

  it("keeps an issue's answered questions out of an archive while one is still open", () => {
    const items = [
      row("q1", "answered", "2026-12-02T08:00:00Z", "2026-12-02T09:00:00Z"),
      row("q2", "open", "2026-12-02T08:30:00Z"),
      row("update", null, "2026-12-02T10:00:00Z"),
    ];
    const keeps = inboxArchiveKeeps(items);
    expect(items.filter(keeps).map((item) => item.id)).toEqual(["q1", "q2"]);
    const done = items.map((item) => (item.id === "q2" ? { ...item, request_state: "answered" as const } : item));
    expect(done.filter(inboxArchiveKeeps(done)).map((item) => item.id)).toEqual([]);
  });

  it("starts a new list after the last one ended", () => {
    const items = [
      row("old", "answered", "2026-12-01T08:00:00Z", "2026-12-01T09:00:00Z"),
      row("new", "open", "2026-12-02T08:00:00Z"),
    ];
    expect(ids(inboxQuestionList(items, "issue-1"))).toEqual(["new"]);
  });
});
