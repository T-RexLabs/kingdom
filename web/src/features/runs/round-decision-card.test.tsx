import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { RoundDecisionCard } from "./round-decision-card";

const decision = { mutateAsync: vi.fn().mockResolvedValue({}), error: null as Error | null };

vi.mock("@/api/hooks", () => ({
  newIdempotencyKey: () => "kd1.1.86400.round-decision.test",
}));
vi.mock("@/api/hooks-runs", () => ({
  useCreateRoundDecision: () => decision,
  useRunExecution: (_runId: string, attemptId: string) => ({
    data: { attempt_id: attemptId, output_status: "settled", settlement_status: "failed", output_text: `VERDICT: REWORK\n\nFinding from ${attemptId}.` },
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
  }),
}));

const run = {
  run_id: "run-1",
  awaiting_round_decision: "validation_gates" as const,
  round_decision: { gate: "validation_gates" as const, rounds: 2, finding_attempt_ids: ["run-1:quality_validation:2", "run-1:security_validation:2"] },
};

describe("round decision card", () => {
  beforeEach(() => {
    decision.mutateAsync.mockClear();
  });

  it("explains the limit and shows every validator's last findings", async () => {
    render(<RoundDecisionCard run={run} onStopRun={vi.fn()} />);
    expect(screen.getByText("Validation Limit Reached")).toBeVisible();
    expect(screen.getByText(/Validation has used its 2 rounds\./)).toBeVisible();
    await userEvent.click(screen.getByText("Last Findings"));
    expect(screen.getByText("Finding from run-1:quality_validation:2.")).toBeVisible();
    expect(screen.getByText("Finding from run-1:security_validation:2.")).toBeVisible();
  });

  it("sends each answer and stops the run through the cancel flow", async () => {
    const onStopRun = vi.fn();
    render(<RoundDecisionCard run={run} onStopRun={onStopRun} />);
    await userEvent.click(screen.getByRole("button", { name: "Continue Without Validation" }));
    expect(decision.mutateAsync).toHaveBeenLastCalledWith(expect.objectContaining({ body: { decision: "continue" } }));
    await userEvent.click(screen.getByRole("button", { name: "One More Round" }));
    expect(decision.mutateAsync).toHaveBeenLastCalledWith(expect.objectContaining({ body: { decision: "one_more_round" } }));
    await userEvent.click(screen.getByRole("button", { name: "Stop Run" }));
    expect(onStopRun).toHaveBeenCalledOnce();
  });
});
