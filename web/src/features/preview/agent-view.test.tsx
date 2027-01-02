import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { AgentViewState, PageOwner } from "@/api/hooks-browser";
import { AgentView } from "./agent-view";

const view = vi.hoisted(() => ({ current: { closed: false, connected: false, unavailable: false } as AgentViewState }));
const watched = vi.hoisted(() => ({ enabled: [] as boolean[], attempts: [] as number[] }));

vi.mock("@/api/hooks-browser", () => ({
  useAgentView: (_runId: string, _owner: unknown, enabled: boolean, _onClosed: () => void, attempt = 0) => {
    watched.enabled.push(enabled);
    watched.attempts.push(attempt);
    return view.current;
  },
}));
vi.mock("./preview-context", () => ({ usePreview: () => ({ layout: "docked" }) }));

const page = { owner_kind: "attempt" as const, owner_id: "attempt-1", role: "builder", address: "http://localhost:51182/recipes?q=soup", title: "Recipes", width: 390, height: 844 };

function show(state: Partial<AgentViewState>, closed = false, owner: PageOwner = { kind: "attempt", id: "attempt-1" }) {
  view.current = { closed: false, connected: false, unavailable: false, ...state };
  const header = vi.fn(() => null);
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AgentView runId="run-1" owner={owner} closed={closed} header={header} />
    </QueryClientProvider>,
  );
  return header;
}

describe("AgentView", () => {
  it("waits for the agent's page while the stream connects", () => {
    show({ connected: true, page });
    expect(screen.getByRole("status").textContent).toContain("Waiting for the agent's page");
    expect(screen.getByText("Connecting")).toBeTruthy();
    expect(watched.enabled.at(-1)).toBe(true);
  });

  it("shows what the agent sees, where it is and at what size, and opens the page in a new tab", () => {
    const header = show({ connected: true, page, frame: "data:image/jpeg;base64,AAAA", frameWidth: 390, frameHeight: 844 });
    expect(screen.getByRole("img", { name: "What the agent sees: Recipes" }).getAttribute("src")).toBe("data:image/jpeg;base64,AAAA");
    expect(screen.getByText("Live")).toBeTruthy();
    expect(screen.getByText("/recipes?q=soup")).toBeTruthy();
    expect(screen.getByText("390 × 844")).toBeTruthy();
    expect(header).toHaveBeenLastCalledWith(page.address);
  });

  it("draws the agent's cursor over the frame once it acts, and nowhere else", () => {
    const frame = { connected: true, page, frame: "data:image/jpeg;base64,AAAA", frameWidth: 390, frameHeight: 844 };
    show(frame);
    expect(screen.queryByTestId("agent-cursor")).not.toBeInTheDocument();
    cleanup();
    show({ ...frame, pointer: { action: "click", x: 10, y: 20, width: 100, height: 40, seq: 1 } });
    expect(screen.getByTestId("agent-cursor")).toBeInTheDocument();
    cleanup();
    show({ ...frame, closed: true, pointer: { action: "click", x: 10, y: 20, width: 100, height: 40, seq: 1 } });
    expect(screen.queryByTestId("agent-cursor")).not.toBeInTheDocument();
  });

  it("says the page closed when the agent's step ended, and stops watching it", () => {
    show({ page }, true);
    expect(screen.getByText("This agent closed its page when its step ended.")).toBeTruthy();
    expect(screen.getByText("Closed")).toBeTruthy();
    expect(watched.enabled.at(-1)).toBe(false);
  });

  it("speaks of the planner and its turn for the planner's page", () => {
    show({ connected: true, page, frame: "data:image/jpeg;base64,AAAA", frameWidth: 390, frameHeight: 844 }, false, { kind: "planner", id: "turn-1" });
    expect(screen.getByRole("img", { name: "What the planner sees: Recipes" })).toBeTruthy();
    cleanup();
    show({ page }, true, { kind: "planner", id: "turn-1" });
    expect(screen.getByText("The planner closed its page when its turn ended.")).toBeTruthy();
  });

  it("tells a failed stream apart from a closed page", () => {
    show({ unavailable: true, page });
    expect(screen.getByRole("alert").textContent).toContain("can't be watched right now");
    expect(screen.getByText("Unavailable")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(watched.attempts.at(-1)).toBe(1);
  });
});
