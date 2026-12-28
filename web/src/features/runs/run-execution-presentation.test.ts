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
		const usageLimit = presentRunNodeExecution(node({ failure: { code: "llm_usage_limit_reached", classification: "non_retryable", category: "provider", retryable: false, operator_text: "The provider usage limit was reached." } }));
		expect(rateLimit).toMatchObject({ heading: "Retry Scheduled", timeline: { label: "Retry Scheduled - Rate Limit" } });
		expect(usageLimit).toMatchObject({ heading: "Usage Limit Reached", description: "The provider usage limit was reached.", requiredAction: "Required Action: Restore provider capacity, then resume or rerun this step, or start a new run with another model." });
	});

	it("names content-policy retries and asks the operator to sign in again", () => {
		const recovery = { source_attempt_id: "a", source_node_run_id: "n", scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z", trigger: "automatic_retry" as const };
		const filtered = presentRunNodeExecution(node({ recovery: { ...recovery, phase: "scheduled", reason_code: "llm_content_filtered", retry_index: 1, retry_max: 1 } }));
		const signIn = presentRunNodeExecution(node({ failure: { code: "llm_authentication_failed", classification: "non_retryable", category: "provider", retryable: false, operator_text: "The provider rejected the sign-in." } }));
		expect(filtered).toMatchObject({ heading: "Retry Scheduled", timeline: { label: "Retry Scheduled - Content Policy" } });
		expect(signIn).toMatchObject({ heading: "Sign-In Required", requiredAction: "Required Action: Sign in to the provider again in OpenCode, then resume or rerun this step." });
	});

	it("says why Kingdom didn't retry a step that had already changed something", () => {
		const failure = { code: "llm_rate_limited", classification: "conditional_limited", category: "provider" as const, retryable: true, operator_text: "The provider rate limit was reached." };
		const presentation = presentRunNodeExecution(node({ failure }), { status: "failed", not_retried: "changed_something" });
		expect(presentation).toMatchObject({
			status: "failed",
			heading: "Step Failed",
			description: "The provider rate limit was reached.",
			notRetriedReason: "Kingdom didn't retry it because the step had already changed files or run a command.",
			failureDetail: "conditional limited (llm_rate_limited)",
			requiredAction: "Required Action: Resume to continue from its work, or rerun the step to start over.",
		});
		expect(presentation.retryDetail).toBeUndefined();
	});

	it("doesn't offer Resume for a blocked prompt the step had already acted on", () => {
		const failure = { code: "llm_content_filtered", classification: "conditional_limited", category: "provider" as const, retryable: true, operator_text: "The provider stopped this response under its content policy." };
		const presentation = presentRunNodeExecution(node({ failure }), { status: "failed", not_retried: "changed_something" });
		expect(presentation).toMatchObject({
			heading: "Blocked by Content Policy",
			notRetriedReason: "Kingdom didn't retry it because the step had already changed files or run a command.",
			requiredAction: "Required Action: Rerun this step to start over. If the provider flags it again, start a new run with a reworded Work Order or another model.",
		});
	});

	it("shows a failure Kingdom never retries as the failure itself", () => {
		const presentation = presentRunNodeExecution(node({ failure: { code: "provider_empty_output", classification: "non_retryable", category: "provider", retryable: false, operator_text: "The provider returned no output." } }), { status: "failed" });
		expect(presentation).toMatchObject({ heading: "Step Failed", description: "The provider returned no output.", requiredAction: "Required Action: Resolve the issue, then resume or rerun this step." });
	});

	describe("after automatic retries are exhausted", () => {
		const exhausted = (reason_code: string, retry_index = 1) => ({ phase: "exhausted" as const, trigger: "automatic_retry" as const, reason_code, source_attempt_id: "a", source_node_run_id: "n", retry_index, retry_max: retry_index, scheduled_at: "2026-03-01T10:00:00Z", last_updated_at: "2026-03-01T10:00:00Z" });

		it("says the provider blocked the prompt, in its words, and what can still help", () => {
			const failure = { code: "llm_content_filtered", classification: "conditional_limited", category: "provider" as const, retryable: true, operator_text: "Invalid prompt: your prompt was flagged as potentially violating our usage policy." };
			const presentation = presentRunNodeExecution(node({ failure, recovery: exhausted("llm_content_filtered") }));
			expect(presentation).toMatchObject({
				heading: "Blocked by Content Policy",
				description: "Invalid prompt: your prompt was flagged as potentially violating our usage policy.",
				retryDetail: "Automatic retry 1 of 1",
				failureDetail: "conditional limited (llm_content_filtered)",
				requiredAction: "Required Action: Rerun this step to start over. If the provider flags it again, start a new run with a reworded Work Order or another model.",
				timeline: { label: "Retries Exhausted - Content Policy" },
			});
		});

		it("shows the last failure of a step with no advice of its own", () => {
			const failure = { code: "transient_transport", classification: "transient", category: "provider" as const, retryable: true, operator_text: "The provider closed the connection." };
			const presentation = presentRunNodeExecution(node({ failure, recovery: exhausted("transient_transport", 3) }));
			expect(presentation).toMatchObject({ heading: "Retries Exhausted", description: "The provider closed the connection.", requiredAction: "Required Action: Resolve the issue, then resume or rerun this step." });
		});

		it("follows the step's current failure when it differs from the retried one", () => {
			const failure = { code: "llm_usage_limit_reached", classification: "non_retryable", category: "provider" as const, retryable: false, operator_text: "The provider usage limit was reached." };
			const presentation = presentRunNodeExecution(node({ failure, recovery: exhausted("llm_rate_limited") }));
			expect(presentation).toMatchObject({
				heading: "Usage Limit Reached",
				description: "The provider usage limit was reached.",
				requiredAction: "Required Action: Restore provider capacity, then resume or rerun this step, or start a new run with another model.",
				timeline: { label: "Retries Exhausted - Rate Limit" },
			});
		});

		it("counts the retries when no failure is known", () => {
			expect(presentRunNodeExecution(node({ recovery: exhausted("timeout") })).description).toBe("Kingdom could not complete this step after 1 automatic retry.");
			expect(presentRunNodeExecution(node({ recovery: exhausted("timeout", 3) })).description).toBe("Kingdom could not complete this step after 3 automatic retries.");
		});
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
