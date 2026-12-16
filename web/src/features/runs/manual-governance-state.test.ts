import { describe, expect, it } from "vitest";
import { describeManualGovernanceState, pendingDecisionStage, runPlanStateLabel } from "./manual-governance-state";

describe("manual governance state", () => {
  it("requires autonomous_approvals to be false before exposing manual actions", () => {
    const state = describeManualGovernanceState({
      display_state: "awaiting_plan_decision",
      plan_state: "awaiting_plan_decision",
      autonomous_approvals: true,
    });

    expect(state.isAwaitingPlanApproval).toBe(false);
    expect(state.isAwaitingFinalApproval).toBe(false);
    expect(state.noticeTitle).toBeNull();
  });

  it("keeps autonomous plan-state copy neutral for inconsistent rows", () => {
    expect(runPlanStateLabel({
      display_state: "awaiting_plan_decision",
      plan_state: "awaiting_plan_decision",
      autonomous_approvals: true,
    })).toBe("Awaiting Plan Decision");
  });

  it("preserves manual approval labels for explicit manual-governance runs", () => {
    const state = describeManualGovernanceState({
      display_state: "awaiting_final_decision",
      plan_state: "approved",
      autonomous_approvals: false,
    });

    expect(state.isAwaitingFinalApproval).toBe(true);
    expect(state.noticeTitle).toBe("Awaiting Your Final Approval");
  });
});

describe("pending decision stage", () => {
  it("names the decision a manual-approval run waits on you for, and none for a run that approves itself", () => {
    expect(pendingDecisionStage({ display_state: "awaiting_plan_decision", plan_state: "awaiting_plan_decision", autonomous_approvals: false })).toBe("plan");
    expect(pendingDecisionStage({ display_state: "awaiting_final_decision", plan_state: "approved", autonomous_approvals: false })).toBe("final");
    expect(pendingDecisionStage({ display_state: "running", plan_state: "approved", autonomous_approvals: false })).toBeNull();
    expect(pendingDecisionStage({ display_state: "awaiting_final_decision", plan_state: "approved", autonomous_approvals: true })).toBeNull();
  });
  it("asks for a round decision whatever the approval setting", () => {
    for (const autonomous_approvals of [true, false]) {
      expect(pendingDecisionStage({ display_state: "awaiting_round_decision", plan_state: "approved", autonomous_approvals })).toBe("round_limit");
    }
  });
});
