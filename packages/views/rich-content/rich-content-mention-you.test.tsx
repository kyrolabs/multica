/**
 * A member @mention chip that names `highlightMemberId` gets `.mention-you`;
 * other chips do not. The settled render cache must not freeze the class.
 */
import { describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";

vi.mock("../issues/hooks", () => ({
  useResolveIssueIdentifier: () => null,
}));

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
    useTimeAgo: () => "just now",
  };
});

vi.mock("@multica/core/api", () => ({
  api: { getAttachmentTextContent: vi.fn() },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/acme/issues/${id}`,
    projectDetail: (id: string) => `/acme/projects/${id}`,
  }),
  useWorkspaceSlug: () => "acme",
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  useOptionalNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  resolveClickIntent: () => "push",
  useAppOrigin: () => null,
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => (
    <a href={href}>{children}</a>
  ),
}));

vi.mock("../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId }: { issueId: string }) => <span>{issueId}</span>,
}));

vi.mock("../projects/components/project-chip", () => ({
  ProjectChip: ({ projectId }: { projectId: string }) => <span>{projectId}</span>,
}));

vi.mock("../editor/link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

// Surface what the file-card renderer received, so the assertion is about the
// emitted attachment rather than incidental chrome.
vi.mock("../editor/attachment", () => ({
  Attachment: ({ attachment }: { attachment: { url: string; filename: string } }) => (
    <span data-testid="file-card" data-url={attachment.url}>
      {attachment.filename}
    </span>
  ),
}));


import { RichContent } from "./rich-content";

const me = "7898c385-c69a-4857-b6e2-6066871e650a";
const other = "11111111-1111-1111-1111-111111111111";
const content = `[@Me](mention://member/${me}) [@Other](mention://member/${other}) [@Bot](mention://agent/${me})`;

const chips = (container: HTMLElement) =>
  Array.from(container.querySelectorAll(".mention")).map((el) => [el.textContent, el.classList.contains("mention-you")]);

describe("RichContent highlightMemberId", () => {
  it("marks only the chip that mentions the highlighted member", () => {
    const { container } = render(<RichContent content={content} highlightMemberId={me} />);
    expect(chips(container)).toEqual([["@Me", true], ["@Other", false], ["@Bot", false]]);
  });

  it("marks nothing without a highlighted member, and the cache does not freeze it", () => {
    const plain = render(<RichContent content={content} />);
    expect(chips(plain.container).every(([, marked]) => !marked)).toBe(true);
    plain.unmount();
    const { container } = render(<RichContent content={content} highlightMemberId={me} />);
    expect(chips(container)[0]).toEqual(["@Me", true]);
  });
});
