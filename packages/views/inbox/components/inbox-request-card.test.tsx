import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { I18nProvider } from "@multica/core/i18n/react";
import { inboxListOptions } from "@multica/core/inbox/queries";
import { issueDetailOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { InboxItem, Issue, IssueDecision, TimelineEntry } from "@multica/core/types";

const DESCRIPTION = "Background on the launch.\n\n[@me](mention://member/me) can you pick the launch date?";
import { getTestResources } from "../../test/i18n";
import { askedQuestion, InboxRequestCards } from "./inbox-request-card";

vi.mock("sonner", () => ({ toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() }) }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Chief of Staff", getActorAvatarUrl: () => null, getActorInitials: () => "CS" }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

const api = {
  createComment: vi.fn(async () => ({ id: "reply-1", author_type: "member", author_id: "me", content: "Approve", created_at: "", updated_at: "" })),
  closeInboxRequest: vi.fn(async (id: string) => ({ id })),
  listInbox: vi.fn(async () => []),
  getInboxUnreadSummary: vi.fn(async () => []),
  listIssueDecisions: vi.fn(async (): Promise<IssueDecision[]> => []),
  answerIssueDecision: vi.fn(async () => null),
  listTimeline: vi.fn(async () => []),
};

function item(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "req-1", workspace_id: "ws", recipient_type: "member", recipient_id: "me",
    actor_type: "agent", actor_id: "agent-1", type: "mentioned", severity: "info",
    issue_id: "issue-1", title: "Campaign", body: "[@S](mention://member/me) KYRO-57: approve the text?",
    issue_status: "todo", read: true, archived: false, created_at: "2026-11-29T08:00:00Z",
    details: { comment_id: "question-1", mention_via: "member" }, request_state: "open",
    ...overrides,
  };
}

function cardsTree(selected: InboxItem, qc: QueryClient, onDone?: () => void) {
  return (
    <I18nProvider locale="en" resources={getTestResources()}>
      <QueryClientProvider client={qc}>
        <WorkspaceSlugProvider slug="acme">
          <InboxRequestCards wsId="ws" item={selected} onDone={onDone} />
        </WorkspaceSlugProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
}

function renderCards(items: InboxItem[], selected: InboxItem = items[0]!, timeline: TimelineEntry[] = [], onDone?: () => void) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(inboxListOptions("ws").queryKey, items);
  qc.setQueryData(issueTimelineOptions("issue-1").queryKey, timeline);
  qc.setQueryData(issueDetailOptions("ws", "issue-1").queryKey, { id: "issue-1", description: DESCRIPTION } as unknown as Issue);
  return { ...render(cardsTree(selected, qc, onDone)), qc };
}

beforeEach(() => setApiInstance(api as unknown as ApiClient));
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("InboxRequestCards", () => {
  it("shows the selected request, its question and who asked", () => {
    renderCards([item({}), item({ id: "req-2", body: "the other question" })]);
    expect(screen.getAllByRole("region", { name: "Needs your answer" })).toHaveLength(1);
    expect(screen.getByText("@S KYRO-57: approve the text?")).toBeInTheDocument();
    expect(screen.getByText(/Chief of Staff/)).toBeInTheDocument();
    expect(screen.queryByText("the other question")).toBeNull();
  });

  it("shows only the asker's question, not the report around it", () => {
    const comment = [
      "## What I did",
      "Built the page and ran the checks. See https://example.com/page?tab=1 for the run.",
      "[@S](mention://member/me) KYRO-57: start the paid campaign at 300 € a month? Reply 1 or 2.",
      "1. Yes, start Monday (my pick)\n2. No, wait for the trial data",
      "Report: 12 pages changed.",
    ].join("\n\n");
    renderCards([item({})], undefined, [
      { type: "comment", id: "question-1", actor_type: "agent", actor_id: "agent-1", created_at: "", content: comment } as TimelineEntry,
    ]);
    const text = screen.getByText(/start the paid campaign/).textContent ?? "";
    expect(text).toContain("1. Yes, start Monday");
    expect(text).not.toContain("What I did");
    expect(text).not.toContain("Report: 12 pages");
  });

  it("shows the whole comment, as it reads now, past a long introduction", () => {
    const long = "Context. ".repeat(60) + "Which option do you approve?";
    renderCards([item({ body: long.slice(0, 50) })], undefined, [
      { type: "comment", id: "question-1", actor_type: "agent", actor_id: "agent-1", created_at: "", content: long } as TimelineEntry,
    ]);
    expect(screen.getByText(/Which option do you approve\?$/)).toBeInTheDocument();
  });

  it("quotes the description's paragraph that mentions the viewer, for a mention there", () => {
    renderCards([item({ body: "", details: { mention_via: "member" } })]);
    expect(screen.getByText("@me can you pick the launch date?")).toBeInTheDocument();
    expect(screen.queryByText(/Background/)).toBeNull();
  });

  it("posts the reply in the question's thread, carrying its request", async () => {
    renderCards([item({})]);
    fireEvent.change(screen.getByLabelText("Reply in the thread"), { target: { value: "Approve" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(api.createComment).toHaveBeenCalled());
    const call = api.createComment.mock.calls[0] as unknown as unknown[];
    const options = call[7] as { inboxRequestId: string; idempotencyKey: string };
    expect([call[0], call[1], call[3], options.inboxRequestId]).toEqual(["issue-1", "Approve", "question-1", "req-1"]);
    expect(options.idempotencyKey).toBeTruthy();
  });

  it("retries a failed send with the same key, so the reply posts once", async () => {
    api.createComment.mockRejectedValueOnce(new Error("offline"));
    renderCards([item({})]);
    fireEvent.change(screen.getByLabelText("Reply in the thread"), { target: { value: "Approve" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(api.createComment).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByRole("button", { name: "Send" })).not.toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(api.createComment).toHaveBeenCalledTimes(2));
    const keys = api.createComment.mock.calls.map((c) => ((c as unknown as unknown[])[7] as { idempotencyKey: string }).idempotencyKey);
    expect(keys[0]).toBe(keys[1]);
  });

  it("keeps a draft to its own request when another request on the issue is selected", () => {
    const a = item({});
    const b = item({ id: "req-2", body: "the other question", details: { comment_id: "question-2", mention_via: "member" } });
    const view = renderCards([a, b], a);
    fireEvent.change(screen.getByLabelText("Reply in the thread"), { target: { value: "for A only" } });
    view.rerender(cardsTree(b, view.qc));
    expect(screen.getByLabelText("Reply in the thread")).toHaveValue("");
  });

  it("replies to a mention in the description on the issue, carrying its request", async () => {
    renderCards([item({ details: { mention_via: "member" } })]);
    fireEvent.change(screen.getByLabelText("Reply on the issue"), { target: { value: "Yes" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(api.createComment).toHaveBeenCalled());
    const call = api.createComment.mock.calls[0] as unknown as unknown[];
    expect(call[3]).toBeUndefined();
    expect((call[7] as { inboxRequestId: string }).inboxRequestId).toBe("req-1");
  });

  it("shows a decision's options with the pick marked, and answers by option", async () => {
    api.listIssueDecisions.mockResolvedValueOnce([
      {
        id: "dec-1", issue_id: "issue-1", comment_id: "question-1", asker_type: "agent", asker_id: "agent-1",
        recipient_id: "me", question: "Send campaign 1 today?", options: ["Send today", "Wait for Monday"], pick: 1,
        state: "open", answer_option: null, answer: null, created_at: "", closed_at: null,
      },
    ]);
    renderCards([item({})]);
    const group = await screen.findByRole("group", { name: "Options" });
    expect(screen.getByText("Send campaign 1 today?")).toBeInTheDocument();
    expect(group).toHaveTextContent("Send today · suggested");
    fireEvent.click(screen.getByRole("button", { name: "Wait for Monday" }));
    await waitFor(() => expect(api.answerIssueDecision).toHaveBeenCalledWith("issue-1", "dec-1", { option: 2 }));
  });

  it("shows no options to another member mentioned in a decision's question", async () => {
    api.listIssueDecisions.mockResolvedValueOnce([
      {
        id: "dec-1", issue_id: "issue-1", comment_id: "question-1", asker_type: "agent", asker_id: "agent-1",
        recipient_id: "someone-else", question: "Send campaign 1 today?", options: ["Send today", "Wait"], pick: 1,
        state: "open", answer_option: null, answer: null, created_at: "", closed_at: null,
      },
    ]);
    renderCards([item({})]);
    await waitFor(() => expect(api.listIssueDecisions).toHaveBeenCalled());
    expect(screen.queryByRole("group", { name: "Options" })).toBeNull();
    expect(screen.getByLabelText("Reply in the thread")).toBeInTheDocument();
  });

  it("closes the request without an answer, then moves on", async () => {
    const onDone = vi.fn();
    renderCards([item({})], undefined, [], onDone);
    fireEvent.click(screen.getByRole("button", { name: "Close without answer" }));
    await waitFor(() => expect(api.closeInboxRequest).toHaveBeenCalledWith("req-1"));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
  });

  it("moves on after a confirmed snooze, and stays on a failed one", async () => {
    const onDone = vi.fn();
    const snoozeInbox = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ id: "req-1" });
    Object.assign(api, { snoozeInbox });
    renderCards([item({})], undefined, [], onDone);
    const snoozeOnce = async () => {
      fireEvent.click(screen.getByRole("button", { name: "Snooze" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: /1 hour/ }));
    };
    await snoozeOnce();
    await waitFor(() => expect(snoozeInbox).toHaveBeenCalledTimes(1));
    expect(onDone).not.toHaveBeenCalled();
    await snoozeOnce();
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
  });

  it("moves on after a sent reply, and stays on a failed one", async () => {
    const onDone = vi.fn();
    api.createComment.mockRejectedValueOnce(new Error("offline"));
    renderCards([item({})], undefined, [], onDone);
    fireEvent.change(screen.getByLabelText("Reply in the thread"), { target: { value: "Approve" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Send" })).not.toBeDisabled());
    expect(onDone).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
  });

  it("offers no reply box for an assignment, only snooze and close", () => {
    renderCards([item({ type: "issue_assigned", details: {} })]);
    expect(screen.getByText("Assigned to you")).toBeInTheDocument();
    expect(screen.queryByLabelText("Reply in the thread")).toBeNull();
    expect(screen.getByRole("button", { name: "Close without answer" })).toBeInTheDocument();
  });

  it("renders nothing once the request is no longer open", () => {
    const { container } = renderCards([item({ request_state: "closed" })]);
    expect(container).toBeEmptyDOMElement();
  });
});

describe("askedQuestion", () => {
  const me = "[@S](mention://member/me)";
  it("keeps a one-paragraph text whole", () => {
    expect(askedQuestion(`${me} approve the text?`, "me")).toBe(`${me} approve the text?`);
  });
  it("takes the next paragraph when the one naming the recipient is only the mention", () => {
    expect(askedQuestion(`Intro.\n\n${me}\n\nShip it today\n\nDetails.`, "me")).toBe(`${me}\n\nShip it today`);
  });
  it("ignores a ? inside a link", () => {
    expect(askedQuestion(`See https://x.test/a?b=1 now.\n\n${me} the text is final.`, "me")).toBe(`${me} the text is final.`);
  });
  it("prefers the recipient's own ask to another member's question", () => {
    const pat = "[@Pat](mention://member/pat)";
    expect(askedQuestion(`${pat} When will the tests finish?\n\n${me} Please approve the release.`, "me")).toBe(`${me} Please approve the release.`);
  });
  it("leaves out a question above a standalone mention that is addressed to someone else", () => {
    const pat = "[@Pat](mention://member/pat)";
    expect(askedQuestion(`${pat} When will the tests finish?\n\n${me}\n\nCan you approve the release?`, "me")).toBe(
      `${me}\n\nCan you approve the release?`,
    );
  });
  it("passes over a standalone mention with nothing to keep around it", () => {
    expect(askedQuestion(`Please approve on Friday. ${me}\n\nThe build is green.\n\n${me}`, "me")).toBe(`Please approve on Friday. ${me}`);
  });
  it("keeps the question written above a mention that stands on its own line, with its options", () => {
    const text = `KYRO-186: plan the switch? Reply "1" or "2".\n\n${me}\n\n1. Yes (my pick)\n2. No\n\nChecklist: KYRO-186.`;
    expect(askedQuestion(text, "me")).toBe(`KYRO-186: plan the switch? Reply "1" or "2".\n\n${me}\n\n1. Yes (my pick)\n2. No`);
  });
  it("takes a question ending in ？", () => {
    expect(askedQuestion(`Report.\n\n${me} 承認しますか？\n\nDetails.`, "me")).toBe(`${me} 承認しますか？`);
  });
  it("falls back to an unaddressed question only when no paragraph names the recipient", () => {
    expect(askedQuestion("Report done.\n\nShould we ship today?\n\nDetails.", "me")).toBe("Should we ship today?");
  });
  it("returns text that names no one and asks nothing whole", () => {
    expect(askedQuestion("One.\n\nTwo.", "me")).toBe("One.\n\nTwo.");
  });
});
