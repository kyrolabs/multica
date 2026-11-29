// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isOpenRequest, matchesInboxSplit } from "./requests";

describe("inbox requests", () => {
  it("lists only open requests on Needs you, and every other row on Updates", () => {
    for (const [state, requests] of [["open", true], ["answered", false], ["closed", false], [null, false], [undefined, false]] as const) {
      expect(isOpenRequest({ request_state: state })).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "requests")).toBe(requests);
      expect(matchesInboxSplit({ request_state: state }, "updates")).toBe(!requests);
    }
  });
});
