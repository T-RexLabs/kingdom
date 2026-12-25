import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { TestThemeProvider } from "@/test/theme-provider";
import { RunOpenItems } from "./run-open-items";

const navigate = vi.fn();
const createSession = {
  mutateAsync: vi.fn(),
  retryRecovery: vi.fn(),
  isPending: false,
  hasRecovery: false,
  error: null as Error | null,
};

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, ...props }: { children: ReactNode; to: string; params?: Record<string, string> }) => (
    <a href={to.replace("$sessionId", params?.sessionId ?? "")} {...props}>{children}</a>
  ),
  useNavigate: () => navigate,
}));

vi.mock("@/features/work-orders/use-create-planning-session-navigation", () => ({
  useCreatePlanningSessionNavigation: () => createSession,
}));

let client = new QueryClient();

function renderItems(openItems: Parameters<typeof RunOpenItems>[0]["openItems"]) {
  client = new QueryClient();
  client.setQueryData(["runs", "run-1"], { run_id: "run-1", open_items: openItems });
  return render(
    <QueryClientProvider client={client}>
      <TestThemeProvider>
        <RunOpenItems runId="run-1" openItems={openItems} />
      </TestThemeProvider>
    </QueryClientProvider>,
  );
}

const currency = { text: "Confirm the currency.", raised_by: [{ node_id: "plan_drafting", required_role: "plan-author" }] };
const openedSession = { to: "/work-orders/planning/$sessionId", params: { sessionId: "session-9" } };

describe("RunOpenItems", () => {
  beforeEach(() => {
    navigate.mockReset();
    createSession.mutateAsync.mockReset();
    createSession.retryRecovery.mockReset();
    createSession.hasRecovery = false;
    createSession.error = null;
  });

  it("says when items show as each step raised them, and names each step once", () => {
    renderItems({
      summarized: false,
      items: [
        { text: "The director must approve the limits.", raised_by: [{ node_id: "plan_drafting", required_role: "plan-author" }] },
        { text: "Director approval is still needed.", raised_by: [{ node_id: "quality_validation", required_role: "qa-validator" }, { node_id: "quality_validation_2", required_role: "qa-validator" }] },
      ],
    });
    expect(screen.getByText(/Shown as each step raised them/)).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    expect(screen.getAllByText(/^Raised by /).map((node) => node.textContent)).toEqual([
      expect.not.stringContaining(" and "),
      expect.not.stringContaining(" and "),
    ]);
  });

  it("starts a planning session that follows up the item, then opens it", async () => {
    createSession.mutateAsync.mockResolvedValue({ planning_session_id: "session-9" });
    renderItems({ summarized: true, items: [currency] });

    await userEvent.click(screen.getByRole("button", { name: "Discuss in Planning" }));

    expect(createSession.mutateAsync).toHaveBeenCalledWith({ open_item: { run_id: "run-1", text: "Confirm the currency." } });
    expect(navigate).toHaveBeenCalledWith(openedSession);
    // Back on the run, the item continues that session without waiting for a refetch.
    expect(client.getQueryData<{ open_items: { items: Array<{ planning_session_id?: string }> } }>(["runs", "run-1"])?.open_items.items[0].planning_session_id).toBe("session-9");
  });

  it("confirms an unresolved earlier request instead of starting a second session", async () => {
    createSession.hasRecovery = true;
    createSession.retryRecovery.mockResolvedValue({ planning_session_id: "session-9" });
    renderItems({ summarized: true, items: [currency] });

    await userEvent.click(screen.getByRole("button", { name: "Discuss in Planning" }));

    expect(createSession.mutateAsync).not.toHaveBeenCalled();
    expect(navigate).toHaveBeenCalledWith(openedSession);
  });

  it("continues the item's planning session once there is one", () => {
    renderItems({ summarized: true, items: [{ ...currency, planning_session_id: "session-9" }] });
    expect(screen.queryByRole("button", { name: "Discuss in Planning" })).not.toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Continue in Planning" });
    expect(link).toHaveAttribute("href", "/work-orders/planning/session-9");
    expect(link).toHaveAccessibleDescription("Confirm the currency.");
  });

  it("shows why a session couldn't start", () => {
    createSession.error = new Error("Planning isn't available right now.");
    renderItems({ summarized: true, items: [currency] });
    expect(screen.getByRole("alert")).toHaveTextContent("Planning isn't available right now.");
  });
});
