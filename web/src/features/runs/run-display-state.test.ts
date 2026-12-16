import { describe, expect, it } from "vitest";
import { runDisplayBadgeStatus, runDisplayStateLabel } from "./run-display-state";

describe("run display state", () => {
  it("shows every decision a run waits on with the decision's own badge", () => {
    for (const display_state of ["awaiting_plan_decision", "awaiting_round_decision", "awaiting_final_decision"] as const) {
      expect(runDisplayBadgeStatus({ status: "running", display_state })).toBe(display_state);
    }
    expect(runDisplayStateLabel({ status: "running", display_state: "awaiting_round_decision" })).toBe("Awaiting Round Decision");
    expect(runDisplayBadgeStatus({ status: "running", display_state: "running" })).toBe("running");
  });
});
