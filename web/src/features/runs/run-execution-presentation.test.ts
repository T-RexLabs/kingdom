import { describe, expect, it } from "vitest";
import type { RunNodeExecution } from "@/api/hooks";
import { presentRunNodeExecution, presentRecoveryTimeline } from "./run-execution-presentation";

const node = (overrides: Partial<RunNodeExecution>): Pick<RunNodeExecution, "status" | "failure" | "recovery"> => ({ status: "failed", ...overrides });

describe("run execution presentation", () => {
	it("presents a gate settled at its limit as Not Rerun, not Succeeded", () => {
		const presentation = presentRunNodeExecution(node({ status: "succeeded" }), { status: "succeeded", not_rerun: "limit_reached" });
		expect(presentation).toMatchObject({ status: "not_rerun", tone: "not_rerun", heading: "Not Rerun", description: "This step used all its rounds, so Kingdom didn't run it again." });
	});

	it("says the Operator continued without a gate it settled", () => {
		const presentation = presentRunNodeExecution(node({ status: "succeeded" }), { status: "succeeded", not_rerun: "operator_continued" });
		expect(presentation).toMatchObject({ status: "not_rerun", tone: "not_rerun", heading: "Not Rerun", description: "You chose to continue without this step, so Kingdom didn't run it again." });
	});

	it("presents the gate a run waits on as Waiting for You", () => {
		const presentation = presentRunNodeExecution(node({ status: "awaiting_decision" }));
		expect(presentation).toMatchObject({ status: "awaiting_decision", tone: "awaiting_decision", heading: "Waiting for You" });
	});

  it("keeps canonical cancellation above retained failure and recovery diagnostics", () => {
    const presentation = presentRunNodeExecution(node({ status: "cancelled", failure: { code: "provider_cancelled", classification: "permanent", category: "provider", retryable: false, operator_text: "Guardian recorded provider cancellation." }, recovery: { phase: "exhausted", trigger: "automatic_retry", reason_code: "provider_cancelled", source_attempt_id: "a", source_node_run_id: "n", retry_index: 1, retry_max: 3, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" } }), { status: "cancelled", failure_code: "provider_cancelled", failure_text: "Guardian recorded provider cancellation." });
    expect(presentation).toMatchObject({ status: "cancelled", tone: "cancelled", heading: "Cancelled", description: "This step stopped before completion." });
    expect(presentation.requiredAction).toBeUndefined();
    expect(presentation.failureDetail).toBeUndefined();
  });
	it("keeps rate-limit and usage-limit recovery copy and actions distinct", () => {
		const rateLimit = presentRunNodeExecution(node({ recovery: { phase: "scheduled", trigger: "automatic_retry", reason_code: "llm_rate_limited", source_attempt_id: "a", source_node_run_id: "n", retry_index: 1, retry_max: 3, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" } }));
		const usageLimit = presentRunNodeExecution(node({ recovery: { phase: "exhausted", trigger: "automatic_retry", reason_code: "llm_usage_limit_reached", source_attempt_id: "a", source_node_run_id: "n", retry_index: 3, retry_max: 3, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" } }));
		expect(rateLimit).toMatchObject({ heading: "Retry Scheduled", timeline: { label: "Retry Scheduled - Rate Limit" } });
		expect(usageLimit).toMatchObject({ heading: "Usage Limit Reached", requiredAction: "Required Action: Restore provider capacity or select another model, then retry this step." });
	});

	it("names content-policy retries and asks the operator to sign in again", () => {
		const recovery = { source_attempt_id: "a", source_node_run_id: "n", scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z", trigger: "automatic_retry" as const };
		const filtered = presentRunNodeExecution(node({ recovery: { ...recovery, phase: "scheduled", reason_code: "llm_content_filtered", retry_index: 1, retry_max: 1 } }));
		const signIn = presentRunNodeExecution(node({ recovery: { ...recovery, phase: "exhausted", reason_code: "llm_authentication_failed", retry_index: 0, retry_max: 0 } }));
		expect(filtered).toMatchObject({ heading: "Retry Scheduled", timeline: { label: "Retry Scheduled - Content Policy" } });
		expect(signIn).toMatchObject({ heading: "Sign-In Required", requiredAction: "Required Action: Sign in to the provider again in OpenCode, then retry this step." });
	});

	it("explains an unresponsive step that is still being stopped without asking the operator to act", () => {
		const presentation = presentRunNodeExecution(node({ status: "blocked", recovery: { phase: "paused", trigger: "automatic_retry", reason_code: "agent_unresponsive", source_attempt_id: "a", source_node_run_id: "n", retry_index: 1, retry_max: 3, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" } }), { status: "paused" });
		expect(presentation).toMatchObject({ heading: "Step Paused", description: "This step stopped responding. Kingdom is making sure it has fully stopped before starting anything new, so two attempts never change your project at the same time." });
		expect(presentation.requiredAction).toBeUndefined();
	});

	it("maps every durable automatic recovery phase to its Phase 9 milestone", () => {
		const base = { trigger: "automatic_retry" as const, reason_code: "timeout", retry_index: 1, retry_max: 3, scheduled_at: "2026-03-01T10:00:00Z" };
		expect(["scheduled", "paused", "running", "recovered", "exhausted"].map((phase) => presentRecoveryTimeline({ ...base, phase: phase as "scheduled" | "paused" | "running" | "recovered" | "exhausted" }).label)).toEqual(["Retry Scheduled - Timeout", "Retry Paused - Previous Attempt Still Running", "Retry Started - Attempt 2", "Retry Recovered - Attempt 2", "Retries Exhausted - Timeout"]);
	});

	it("explains a step Kingdom continues after its own restart", () => {
		const recovery = { trigger: "restart_resume" as const, reason_code: "runtime_interrupted", source_attempt_id: "a", source_node_run_id: "n", retry_index: 0, retry_max: 0, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" };
		expect(presentRunNodeExecution(node({ status: "ready", recovery: { ...recovery, phase: "scheduled" } }))).toMatchObject({
			heading: "Resume After Restart",
			description: "Kingdom stopped while this step was running, so it resumes the step from where it stopped.",
		});
		expect(presentRunNodeExecution(node({ status: "ready", recovery: { ...recovery, trigger: "restart_rerun", phase: "scheduled" } }))).toMatchObject({
			heading: "Rerun After Restart",
			description: "Kingdom stopped while this step was running, so it runs the step again.",
		});
		const failedAgain = presentRunNodeExecution(node({ recovery: { ...recovery, phase: "exhausted" } }));
		expect(failedAgain).toMatchObject({ heading: "Resume After Restart Failed", description: "Kingdom could not finish this step after resuming it.", requiredAction: "Required Action: Resolve the issue, then resume or rerun this step." });
		expect(["scheduled", "running", "recovered", "exhausted"].map((phase) => presentRecoveryTimeline({ ...recovery, phase: phase as "scheduled" | "running" | "recovered" | "exhausted" }).label)).toEqual(["Resume After Restart Scheduled", "Resume After Restart Started", "Resume After Restart Recovered", "Resume After Restart Failed"]);
	});

	it("does not ask the operator to resolve a step Kingdom's own stop interrupted", () => {
		const presentation = presentRunNodeExecution(node({ failure: { code: "runtime_interrupted", classification: "interrupted", category: "runtime", retryable: true, operator_text: "Kingdom stopped while this step was running." } }));
		expect(presentation).toMatchObject({ heading: "Step Interrupted", description: "Kingdom stopped while this step was running." });
		expect(presentation.requiredAction).toBeUndefined();
		expect(presentation.announcement).toBeUndefined();
	});
});
