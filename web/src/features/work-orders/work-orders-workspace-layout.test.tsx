import { render } from "./planning-test-render";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { WorkOrdersWorkspaceLayout } from "./work-orders-workspace-layout";

let mockShowcases: { data: unknown; isSuccess: boolean } = { data: undefined, isSuccess: false };

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...props }: { children: ReactNode }) => (
    <a href="#" {...props}>
      {children}
    </a>
  ),
  Outlet: () => <div data-testid="workspace-outlet">Outlet</div>,
  useRouterState: ({
    select,
  }: {
    select: (state: { location: { pathname: string } }) => string;
  }) => select({ location: { pathname: "/work-orders/planning" } }),
  useNavigate: () => vi.fn(),
  useParams: ({ select }: { select: (params: { sessionId?: string }) => unknown }) => select({}),
}));

vi.mock("@/api/hooks", () => ({
  useShowcases: () => mockShowcases,
  useWorkspaceCapabilities: () => ({ data: { project_root: "/tmp/project" } }),
  usePlanningSessions: () => ({
    data: { items: [] },
    isLoading: false,
    error: null,
    refetch: vi.fn(),
  }),
  useDeletePlanningSession: () => ({
    mutateAsync: vi.fn(),
    isPending: false,
    error: null,
  }),
}));

describe("work orders workspace layout", () => {
  afterEach(() => {
    mockShowcases = { data: undefined, isSuccess: false };
  });

  it("renders left rail, page header, and outlet in 2-column layout", () => {
    render(<WorkOrdersWorkspaceLayout />);

    expect(screen.getByRole("heading", { name: "Planning" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Planning sessions" })).toBeInTheDocument();
    expect(screen.getByTestId("workspace-outlet")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "New Work Order" })).toBeInTheDocument();
  });

  it("keeps the conversation in a bounded viewport without a second page scroll", () => {
    render(<WorkOrdersWorkspaceLayout />);
    const grid = screen.getByTestId("workspace-outlet").closest(".grid");
    expect(grid).toHaveClass("flex-1", "min-h-0");
    expect(screen.getByRole("main")).toHaveClass("min-h-0", "min-w-0");
  });

  it("opens an accessible mobile session switcher with search and a new-session action", async () => {
    render(<WorkOrdersWorkspaceLayout />);
    await userEvent.click(screen.getByRole("button", { name: "Sessions" }));
    const dialog = screen.getByRole("dialog", { name: "Planning Sessions" });
    expect(dialog).toHaveTextContent("New Session");
    expect(dialog.querySelector('input[type="search"]')).toHaveAttribute("aria-label", "Search planning sessions");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("lets a docked Preview take the session list's place, keeping the list a dialog away", () => {
    const originalResizeObserver = globalThis.ResizeObserver;
    const observed: { callback: ResizeObserverCallback; target: Element }[] = [];
    globalThis.ResizeObserver = class {
      private readonly callback: ResizeObserverCallback;
      constructor(callback: ResizeObserverCallback) {
        this.callback = callback;
      }
      observe(target: Element) {
        observed.push({ callback: this.callback, target });
      }
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver;
    mockShowcases = {
      isSuccess: true,
      data: {
        showcases: [{
          id: "shc_1", title: "Signup Mockup", created_at: "2026-12-26T10:00:00Z",
          versions: [{ version: 1, url: "http://localhost:49231/showcases/shc_1/" + "a".repeat(64), sha256: "a".repeat(64), size_bytes: 9, source_run_id: "run", message_id: "m", call_id: "c", created_at: "2026-12-26T10:00:00Z" }],
        }],
      },
    };
    try {
      render(<WorkOrdersWorkspaceLayout />);
      // The pane measures the list's width too, so making way for it can let it dock.
      const split = document.querySelector("aside[aria-label='Preview']")?.parentElement;
      expect(split).toContainElement(screen.getByRole("navigation", { name: "Planning sessions" }));
      act(() => {
        for (const { callback, target } of observed) callback([{ target, contentRect: { width: 1200, height: 800 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
      });
      expect(screen.getByRole("complementary", { name: "Preview" })).toBeVisible();
      expect(screen.queryByRole("navigation", { name: "Planning sessions" })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Sessions" })).not.toHaveClass("lg:hidden");
    } finally {
      globalThis.ResizeObserver = originalResizeObserver;
    }
  });

  it("does not render a right rail draft panel", () => {
    render(<WorkOrdersWorkspaceLayout />);

    expect(screen.queryByText("Current Plan")).not.toBeInTheDocument();
    expect(screen.queryByText("Recent Work Order Runs")).not.toBeInTheDocument();
  });
});

vi.mock("@/theme", async () => ({
  useTheme: (await import("@/test/theme-context")).themeContext,
  useThemeCopy: () => "Work Order",
  useRoleIdentity: () => ({ name: "Planner" }),
  RoleAvatar: () => null,
}));
