import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses";
import type { SnoozedInboxIssue } from "@multica/core/types";
import { SnoozedInboxList } from "./snoozed-inbox-list";

const query = vi.hoisted(() => ({ enabled: [] as boolean[], data: undefined as unknown }));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { enabled?: boolean }) => {
    query.enabled.push(options.enabled !== false);
    return { data: options.enabled === false ? undefined : query.data };
  },
}));
vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (wsId: string, id: string) => ({ queryKey: ["issue", wsId, id] }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog(undefined),
}));
vi.mock("../../issues/components", () => ({ StatusIcon: () => <span /> }));

const entry: SnoozedInboxIssue = {
  issue_id: "issue-3",
  issue_title: "Release",
  issue_identifier: "DEV-3",
  issue_status: "todo",
  item_id: "z1",
  snoozed_until: "2099-01-01T09:00:00Z",
  snoozed_at: "2026-11-10T09:00:00Z",
  updates: 0,
};

describe("SnoozedInboxList", () => {
  it("leads a row with the ticket number", () => {
    query.enabled = [];
    render(<SnoozedInboxList wsId="ws-1" rows={[entry]} selectedKey="" onSelect={() => {}} />);
    expect(screen.getByRole("button")).toHaveTextContent(/^DEV-3Release/);
    expect(query.enabled).not.toContain(true);
  });

  it("fetches the issue for its ticket number when the entry has a title but none", () => {
    query.enabled = [];
    query.data = { id: "issue-3", identifier: "DEV-3", title: "Release", status: "todo" };
    render(
      <SnoozedInboxList wsId="ws-1" rows={[{ ...entry, issue_identifier: undefined }]} selectedKey="" onSelect={() => {}} />,
    );
    expect(query.enabled).toContain(true);
    expect(screen.getByRole("button")).toHaveTextContent(/^DEV-3Release/);
  });
});
