import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { RunNodeAttemptHistoryItem } from "@/api/hooks";
import { RunNotRerunNotice } from "./run-not-rerun-notice";

const requested: Array<string | null | undefined> = [];
vi.mock("@/api/hooks-runs", () => ({
  useRunExecution: (_runId: string, attemptId?: string | null) => {
    requested.push(attemptId);
    return {
      data: attemptId ? { attempt_id: attemptId, output_status: "settled", settlement_status: "failed", output_text: "VERDICT: REWORK\n\nThe meal limit is missing." } : undefined,
      isLoading: false,
      isError: false,
      refetch: vi.fn(),
    };
  },
}));

function attempt(overrides: Partial<RunNodeAttemptHistoryItem>): RunNodeAttemptHistoryItem {
  return {
    attempt_id: `run-1:execution_review:${overrides.attempt}`,
    node_run_id: `nr-${overrides.attempt}`,
    node_id: "execution_review",
    attempt: 1,
    agent_id: "agent",
    required_role: "reviewer",
    execution_mode: "provider_backed",
    status: "failed",
    queued_at: "2026-12-16T10:00:00Z",
    activity_at: "2026-12-16T10:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    stop_retry_available: false,
    superseded: false,
    retry_relationships: [],
    ...overrides,
  } as RunNodeAttemptHistoryItem;
}

describe("run not rerun notice", () => {
  beforeEach(() => {
    requested.length = 0;
  });

  it("explains the step was not run again and shows its last response", () => {
    const attempts = [
      attempt({ attempt: 1, failure_code: "execution_review_rework" }),
      attempt({ attempt: 2, failure_code: "execution_review_rework" }),
      attempt({ attempt: 3, status: "succeeded", not_rerun: "limit_reached" }),
      attempt({ attempt: 4, status: "succeeded", not_rerun: "limit_reached" }),
    ];
    render(<RunNotRerunNotice runId="run-1" attempts={attempts} attempt={4} cause="limit_reached" />);

    expect(screen.getByText(/This step used all its rounds, so Kingdom didn.t run it again\. Its last response, from attempt 2, is below\./)).toBeVisible();
    expect(screen.getByText(/The meal limit is missing\./)).toBeVisible();
    expect(requested).toContain("run-1:execution_review:2");
  });

  it("says the Operator chose to continue without the step", () => {
    const attempts = [
      attempt({ attempt: 1, failure_code: "execution_review_rework" }),
      attempt({ attempt: 2, status: "succeeded", not_rerun: "operator_continued" }),
    ];
    render(<RunNotRerunNotice runId="run-1" attempts={attempts} attempt={2} cause="operator_continued" />);

    expect(screen.getByText(/You chose to continue without this step, so Kingdom didn.t run it again\. Its last response, from attempt 1, is below\./)).toBeVisible();
    expect(screen.queryByText(/used all its rounds/)).not.toBeInTheDocument();
  });
});
