import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { AgentViewState } from "@/api/hooks-browser";
import { AgentView } from "./agent-view";

const view = vi.hoisted(() => ({ current: { closed: false, connected: false } as AgentViewState }));
const watched = vi.hoisted(() => ({ enabled: [] as boolean[] }));

vi.mock("@/api/hooks-browser", () => ({
  useAgentView: (_runId: string, _attemptId: string, enabled: boolean) => {
    watched.enabled.push(enabled);
    return view.current;
  },
}));
vi.mock("./preview-context", () => ({ usePreview: () => ({ layout: "docked" }) }));

const page = { attempt_id: "attempt-1", role: "builder", address: "http://localhost:51182/recipes?q=soup", title: "Recipes", width: 390, height: 844 };

function show(state: AgentViewState) {
  view.current = state;
  const header = vi.fn(() => null);
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AgentView runId="run-1" attemptId="attempt-1" header={header} />
    </QueryClientProvider>,
  );
  return header;
}

describe("AgentView", () => {
  it("waits for the agent's page while the stream connects", () => {
    show({ closed: false, connected: true, page });
    expect(screen.getByRole("status").textContent).toContain("Waiting for the agent's page");
    expect(screen.getByText("Connecting")).toBeTruthy();
    expect(watched.enabled.at(-1)).toBe(true);
  });

  it("shows what the agent sees, where it is and at what size, and opens the page in a new tab", () => {
    const header = show({ closed: false, connected: true, page, frame: "data:image/jpeg;base64,AAAA", frameWidth: 390, frameHeight: 844 });
    expect(screen.getByRole("img", { name: "What the agent sees: Recipes" }).getAttribute("src")).toBe("data:image/jpeg;base64,AAAA");
    expect(screen.getByText("Live")).toBeTruthy();
    expect(screen.getByText("/recipes?q=soup")).toBeTruthy();
    expect(screen.getByText("390 × 844")).toBeTruthy();
    expect(header).toHaveBeenLastCalledWith(page.address);
  });

  it("says the page closed when the agent's step ended", () => {
    show({ closed: true, connected: false, page });
    expect(screen.getByText("This agent closed its page when its step ended.")).toBeTruthy();
    expect(screen.getByText("Closed")).toBeTruthy();
  });
});
