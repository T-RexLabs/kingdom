import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { showcasesQueryKey, type ShowcaseScope } from "@/api/hooks";
import type { PlanningRunViewList } from "@/api/hooks-types";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import { TestThemeProvider } from "@/test/theme-provider";
import { usePreview } from "./preview-context";
import { PreviewProvider } from "./preview-provider";

function Sources() {
  const { sources } = usePreview();
  return (
    <ul>
      {sources.map((source) => (
        <li key={source.id}>{[source.id, source.title, source.kind === "showcase" ? "" : source.runId].join(" | ")}</li>
      ))}
    </ul>
  );
}

const runs: PlanningRunViewList = {
  runs: [
    {
      run_id: "run-2",
      work_order_title: "Session Counter",
      live_app: true,
      last_viewed_at: "2026-12-29T20:00:00Z",
      planner_page: { owner_kind: "planner", owner_id: "turn-1", role: "planning-assistant", planning_session_id: "s-1", address: "http://localhost:51182/", title: "Stillpoint", width: 390, height: 844 },
    },
    { run_id: "run-1", work_order_title: "Docs Only", live_app: false, last_viewed_at: "2026-12-29T19:00:00Z" },
  ],
};

describe("PreviewProvider", () => {
  it("offers a planner chat the Live Apps of the runs its planner opened and its page, each by its run", () => {
    const scope: ShowcaseScope = { kind: "planning", sessionId: "s-1" };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(showcasesQueryKey(scope), { showcases: [] });
    client.setQueryData(plannerKeys.runs("s-1"), runs);
    render(
      <QueryClientProvider client={client}>
        <TestThemeProvider>
          <PreviewProvider scope={scope}>
            <Sources />
          </PreviewProvider>
        </TestThemeProvider>
      </QueryClientProvider>,
    );
    const items = screen.getAllByRole("listitem").map((item) => item.textContent);
    expect(items).toHaveLength(2);
    expect(items[0]).toBe("live:run-2 | Session Counter Live App | run-2");
    expect(items[1]).toMatch(/^agent:planner:turn-1 \| .+'s Browser \| run-2$/);
  });
});
