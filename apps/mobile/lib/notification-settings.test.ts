// @vitest-environment node
import { isValidElement, type ReactNode } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import type { NotificationPreferences } from "@multica/core/types";
import NotificationsSettingsScreen from "@/app/(app)/[workspace]/more/settings/notifications";

const state = vi.hoisted(() => ({
  preferences: {} as NotificationPreferences,
  mutate: vi.fn(),
}));
vi.mock("react-native", () => ({
  ActivityIndicator: "ActivityIndicator", ScrollView: "ScrollView", View: "View",
}));
vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: { preferences: state.preferences } }),
}));
vi.mock("@/data/queries/notification-preferences", () => ({ notificationPreferenceOptions: vi.fn() }));
vi.mock("@/data/mutations/notification-preferences", () => ({
  useUpdateNotificationPreferences: () => ({ mutate: state.mutate }),
}));
vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (select: (s: { currentWorkspaceId: string }) => unknown) =>
    select({ currentWorkspaceId: "workspace-1" }),
}));
vi.mock("@/lib/i18n", () => ({ useT: () => ({ t: (key: string) => key }) }));
vi.mock("@/components/ui/text", () => ({ Text: "Text" }));
vi.mock("@/components/ui/switch", () => ({ Switch: "Switch" }));
vi.mock("@/components/ui/separator", () => ({ Separator: "Separator" }));

type Control = { accessibilityLabel: string; checked: boolean; onCheckedChange: (on: boolean) => void };
function controls(node: ReactNode): Control[] {
  if (Array.isArray(node)) return node.flatMap(controls);
  if (!isValidElement<{ children?: ReactNode } & Control>(node)) return [];
  return [
    ...(node.type as unknown === "Switch" ? [node.props] : []),
    ...controls(node.props.children),
  ];
}
beforeEach(() => { state.preferences = {}; state.mutate.mockReset(); });

it("puts the opt-in first, off, and exposes all new mutable events", () => {
  const switches = controls(NotificationsSettingsScreen());
  expect(switches[0]).toMatchObject({ accessibilityLabel: "groups.actionable_only", checked: false });
  for (const key of ["broadcast_mentions", "unassigned", "assignee_changed", "issue_subscribed",
    "children_done", "blockers_done", "quick_create_done", "quick_create_failed",
    "quick_create_unconfirmed", "autopilot_paused"]) {
    const control = switches.find((s) => s.accessibilityLabel === `groups.${key}`)!;
    expect(control.checked).toBe(true);
    control.onCheckedChange(false);
    expect(state.mutate).toHaveBeenLastCalledWith({ [key]: "muted" });
  }
  expect(switches.some((s) => /quota|app_action|project_owner/.test(s.accessibilityLabel ?? ""))).toBe(false);
});

it.each(["broadcast_mentions", "unassigned", "assignee_changed"] as const)(
  "shows the inherited mute and enables %s independently", (key) => {
    state.preferences = { mentions: "muted", assignments: "muted" };
    const control = controls(NotificationsSettingsScreen()).find((s) => s.accessibilityLabel === `groups.${key}`)!;
    expect(control.checked).toBe(false);
    control.onCheckedChange(true);
    expect(state.mutate).toHaveBeenCalledWith({ mentions: "muted", assignments: "muted", [key]: "all" });
  },
);
