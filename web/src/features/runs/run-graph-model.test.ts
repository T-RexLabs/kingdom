import { describe, expect, it } from "vitest";
import { fitGraph, fittedCanvasHeight, layoutRunGraph, observedProviderRunning } from "./run-graph-model";

describe("run graph evidence", () => {
  it("animates only observed provider execution with a current live connection", () => {
    const running = {
      execution_mode: "provider_backed",
      status: "running",
      started_at: "2026-09-29T10:00:00Z",
    };
    expect(observedProviderRunning(running, true)).toBe(true);
    for (const status of [
      "queued",
      "starting",
      "verifying",
      "paused",
      "succeeded",
    ]) {
      expect(observedProviderRunning({ ...running, status }, true)).toBe(false);
    }
    expect(
      observedProviderRunning({ ...running, started_at: undefined }, true),
    ).toBe(false);
    expect(
      observedProviderRunning(
        { ...running, execution_mode: "runtime_owned" },
        true,
      ),
    ).toBe(false);
    expect(
      observedProviderRunning(
        { ...running, handoff_state: "cancellation_requested" },
        true,
      ),
    ).toBe(false);
    expect(observedProviderRunning(running, false)).toBe(false);
  });

  it("keeps parallel branches and joins aligned while preserving a rework edge", () => {
    const nodes = ["start", "left", "right", "join"].map((node_id) => ({
      node_id,
      state: "pending" as const,
      required_role: "builder",
      execution_ownership: "provider_backed" as const,
    }));
    const edges = [
      { from: "start", to: "left" },
      { from: "start", to: "right" },
      { from: "left", to: "join" },
      { from: "right", to: "join" },
      { from: "join", to: "start", on: "rework" },
    ];
    const layout = layoutRunGraph({ run_id: "run", nodes, edges });
    expect(layout.nodes[1].y).toBe(layout.nodes[2].y);
    expect(layout.nodes[3].y).toBeGreaterThan(layout.nodes[1].y);
    expect(layout.edges).toHaveLength(edges.length);
    expect(layout.edges.find((edge) => edge.on === "rework")?.backward).toBe(
      true,
    );
    expect(layout.width).toBeLessThanOrEqual(800);
  });
});

describe("fitGraph", () => {
  it("shows the whole graph, centered, and never enlarges it", () => {
    const tall = fitGraph({ width: 1000, height: 600 }, { width: 400, height: 1200 });
    expect(tall.k).toBeCloseTo((600 - 32) / 1200);
    expect(tall.y + 1200 * tall.k).toBeLessThanOrEqual(600);
    expect(tall.x * 2 + 400 * tall.k).toBeCloseTo(1000);

    const wide = fitGraph({ width: 500, height: 600 }, { width: 1000, height: 200 });
    expect(wide.k).toBeCloseTo((500 - 32) / 1000);
    expect(wide.y * 2 + 200 * wide.k).toBeCloseTo(600);

    expect(fitGraph({ width: 1000, height: 600 }, { width: 300, height: 200 })).toEqual({ x: 350, y: 200, k: 1 });
  });

  it("sizes the canvas so a graph that fits the width keeps its natural size", () => {
    const small = { width: 400, height: 140 };
    expect(fitGraph({ width: 1100, height: fittedCanvasHeight(1100, small) }, small).k).toBe(1);

    const wide = { width: 1000, height: 300 };
    const height = fittedCanvasHeight(500, wide);
    expect(fitGraph({ width: 500, height }, wide).k).toBeCloseTo((500 - 32) / 1000);
    expect(height).toBeLessThan(300);
  });
});
