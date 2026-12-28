import type { RunAttemptRetryRelationship, RunExecution, RunExecutionFailure, RunNodeAttemptHistoryItem, RunRecoveryState } from "@/api/hooks-types";
import { executionDisplayStatus, isExecutionReworkOutcome } from "./run-status-semantics";
import type { RunStatusTone } from "./run-detail-tones";

export type RecoveryIconKey = "activity" | "play" | "check" | "x" | "rotate" | "alert";

export type RecoveryTimelineInput = {
	label: string;
	status: RunStatusTone;
	iconKey: RecoveryIconKey;
};

export type RunNodeExecutionPresentation = {
	status: string;
	tone: RunStatusTone;
	iconKey: RecoveryIconKey;
	heading: string;
	description: string;
	announcement?: { role: "status" | "alert"; ariaLive: "polite" | "assertive" };
	recoveryKind?: "Automatic Recovery" | RecoveryKindLabel;
	retryDetail?: string;
	failureDetail?: string;
	recoveryReason?: string;
	scheduledAt?: string;
	pauseReason?: string;
	/** Why Kingdom didn't retry a failed step on its own, as its own line. */
	notRetriedReason?: string;
	requiredAction?: string;
	currentAttemptLabel: "Current Attempt";
	historicalAttemptLabel: "Historical Attempt";
	timeline?: RecoveryTimelineInput;
};

/** Why Kingdom didn't run a review or validation step again, in one sentence. */
export function notRerunDescription(cause?: RunExecution["not_rerun"] | null): string {
	return cause === "operator_continued"
		? "You chose to continue without this step, so Kingdom didn't run it again."
		: "This step used all its rounds, so Kingdom didn't run it again.";
}

export type RecoveryLike = Pick<RunRecoveryState, "phase" | "trigger" | "reason_code" | "retry_index" | "retry_max" | "scheduled_at">;

// This is the sole Phase 9 translation of canonical failure and recovery state
// into operator copy. Presentation consumers must not infer recovery from attempt order.
export function presentRunNodeExecution(
	node: { status: string; failure?: RunExecutionFailure; recovery?: RunRecoveryState },
	execution?: Pick<RunExecution, "status" | "failure_code" | "failure_text" | "handoff_state" | "not_rerun" | "not_retried"> & { output_verdict?: string } | null,
): RunNodeExecutionPresentation {
	const recovery = node.recovery;
	const failure = node.failure ?? failureFromExecution(execution);
	const status = executionDisplayStatus(execution ?? { status: node.status });
	const labels = attemptLabels();

	// Cancellation is the canonical outcome. Retained provider failure and retry
	// evidence remains available in diagnostics; it cannot turn cancellation into failure.
	if (status === "cancelled") {
		return { ...labels, status, ...presentStatus(status, execution?.handoff_state) };
	}
	if (recovery) {
		return { ...labels, status, ...presentRecovery(recovery, execution?.handoff_state, failure) };
	}
	if (node.status === "awaiting_decision") {
		return { ...labels, status: node.status, tone: "awaiting_decision", iconKey: "alert", heading: "Waiting for You", description: "This step has used all its rounds. Choose how to continue in the decision at the top of the run." };
	}
	if (status === "not_rerun") {
		return { ...labels, status, tone: "not_rerun", iconKey: "check", heading: "Not Rerun", description: notRerunDescription(execution?.not_rerun) };
	}
	if (status === "rework" || isExecutionReworkOutcome(execution)) {
		return { ...labels, status: "rework", tone: "rework", iconKey: "rotate", heading: "Rework Requested", description: "Changes were requested for this step." };
	}
	if (failure) {
		return { ...labels, status, ...presentFailure(failure, execution?.not_retried) };
	}
	return { ...labels, status, ...presentStatus(status, execution?.handoff_state) };
}

function presentFailure(
	failure: RunExecutionFailure,
	notRetried?: RunExecution["not_retried"],
): Omit<RunNodeExecutionPresentation, "status" | "currentAttemptLabel" | "historicalAttemptLabel"> {
	const base = { tone: "failed", failureDetail: failureDetail(failure) } as const;
	const copy = failureCopy[failure.code];
	if (notRetried === "changed_something") {
		return {
			...base,
			iconKey: "x",
			heading: copy?.heading ?? "Step Failed",
			description: failure.operator_text,
			notRetriedReason: "Kingdom didn't retry it because the step had already changed files or run a command.",
			announcement: { role: "alert", ariaLive: "assertive" },
			// Resume would send a blocked conversation again, so a code's own advice wins.
			requiredAction: copy?.action ? requiredAction(failure.code) : "Required Action: Resume to continue from its work, or rerun the step to start over.",
		};
	}
	// A retryable failure is Kingdom's to retry, or was Kingdom's own stop.
	if (failure.retryable) {
		return { ...base, iconKey: "x", heading: failure.classification === "interrupted" ? "Step Interrupted" : "Step Failed", description: failure.operator_text };
	}
	return {
		...base,
		iconKey: copy?.heading ? "alert" : "x",
		heading: copy?.heading ?? "Step Failed",
		description: failure.operator_text,
		announcement: { role: "alert", ariaLive: "assertive" },
		requiredAction: requiredAction(failure.code),
	};
}

export function presentRecoveryTimeline(recovery: RecoveryLike): RecoveryTimelineInput {
	return presentRecovery(recovery).timeline ?? { label: "Recovery Updated", status: "neutral", iconKey: "activity" };
}

export function presentAttemptHistoryItem(attempt: RunNodeAttemptHistoryItem, currentAttemptID?: string): {
	attemptLabel: string;
	outcome: string;
	error?: string;
	retryRelationships: string[];
} {
	const presentation = presentRunNodeExecution({ status: attempt.status, failure: attempt.failure }, attempt);
	return {
		attemptLabel: `${attempt.attempt_id === currentAttemptID ? presentation.currentAttemptLabel : presentation.historicalAttemptLabel} ${attempt.attempt}`,
		outcome: presentation.heading,
		error: attempt.failure?.operator_text ?? attempt.failure_text,
		retryRelationships: attempt.retry_relationships.map(presentRetryRelationship),
	};
}

function presentRecovery(
	recovery: RecoveryLike,
	handoffState?: RunExecution["handoff_state"],
	failure?: RunExecutionFailure,
): Omit<RunNodeExecutionPresentation, "status" | "currentAttemptLabel" | "historicalAttemptLabel"> {
	const automatic = recovery.trigger === "automatic_retry";
	const recoveryKind = automatic ? "Automatic Recovery" : recoveryKindLabel(recovery.trigger);
	const retryDetail = recovery.retry_max > 0 ? `${automatic ? "Automatic retry" : recoveryKind} ${recovery.retry_index} of ${recovery.retry_max}` : undefined;
	const reason = recoveryReasonLabel(recovery.reason_code);
	const attempt = recovery.retry_index + 1;
	const base = { recoveryKind, retryDetail, scheduledAt: recovery.scheduled_at, recoveryReason: reason } as const;

	if (recovery.phase === "exhausted" && !automatic) {
		return {
			...base,
			tone: "failed", iconKey: "alert", heading: `${recoveryKind} Failed`,
			description: failedRecoveryDescription(recovery.trigger, recoveryKind),
			announcement: { role: "alert", ariaLive: "assertive" },
			requiredAction: "Required Action: Resolve the issue, then resume or rerun this step.",
			timeline: { label: `${recoveryKind} Failed`, status: "failed", iconKey: "alert" },
		};
	}
	if (recovery.phase === "exhausted") {
		// The step's last failure says why it failed; the retry line says Kingdom tried again.
		const code = failure?.code ?? recovery.reason_code;
		return {
			...base,
			tone: "failed", iconKey: "alert", heading: failureCopy[code]?.heading ?? "Retries Exhausted",
			description: failure?.operator_text ?? `Kingdom could not complete this step after ${recovery.retry_index} automatic ${recovery.retry_index === 1 ? "retry" : "retries"}.`,
			failureDetail: failure && failureDetail(failure),
			announcement: { role: "alert", ariaLive: "assertive" },
			requiredAction: requiredAction(code),
			timeline: { label: `Retries Exhausted - ${reason}`, status: "failed", iconKey: "alert" },
		};
	}
	if (recovery.phase === "paused") {
		const restoreFailed = handoffState === "workspace_restore_failed";
		const unresponsive = !restoreFailed && recovery.reason_code === "agent_unresponsive";
		const unsafe = restoreFailed || unresponsive;
		return {
			...base,
			tone: "paused", iconKey: "alert", heading: unsafe ? "Step Paused" : "Retry Paused",
			description: unresponsive
				? "This step stopped responding. Kingdom is making sure it has fully stopped before starting anything new, so two attempts never change your project at the same time."
				: restoreFailed
					? "Kingdom could not confirm that the previous agent stopped. Resolve the process before retrying."
					: "Kingdom is waiting for the previous attempt to stop before starting the retry.",
			announcement: { role: "status", ariaLive: "polite" },
			pauseReason: unresponsive ? "Waiting for the unresponsive step to stop." : restoreFailed ? "Previous agent process requires resolution." : "Previous attempt is still running.",
			requiredAction: restoreFailed ? "Required Action: Resolve the previous agent process before retrying." : undefined,
			timeline: { label: unsafe ? "Step Paused - Previous Agent Still Running" : "Retry Paused - Previous Attempt Still Running", status: "paused", iconKey: "alert" },
		};
	}
	if (recovery.phase === "running") {
		return {
			...base,
			tone: "running", iconKey: "rotate", heading: automatic ? "Retry Running" : `${recoveryKind} Running`,
			description: automatic ? "Kingdom is trying this step again now." : `Kingdom is running the ${recoveryKind.toLowerCase()} now.`,
			announcement: { role: "status", ariaLive: "polite" },
			timeline: { label: automatic ? `Retry Started - Attempt ${attempt}` : `${recoveryKind} Started`, status: "running", iconKey: "rotate" },
		};
	}
	if (recovery.phase === "recovered") {
		return {
			...base,
			tone: "succeeded", iconKey: "check", heading: automatic ? "Retry Recovered" : `${recoveryKind} Recovered`,
			description: automatic ? "The retry succeeded, and this step resumed." : `This step completed after the ${recoveryKind.toLowerCase()}.`,
			announcement: { role: "status", ariaLive: "polite" },
			timeline: { label: automatic ? `Retry Recovered - Attempt ${attempt}` : `${recoveryKind} Recovered`, status: "succeeded", iconKey: "check" },
		};
	}
	return {
		...base,
		tone: "ready", iconKey: "rotate", heading: automatic ? "Retry Scheduled" : recoveryKind,
		description: scheduledRecoveryDescription(recovery, recoveryKind),
		announcement: { role: "status", ariaLive: "polite" },
		timeline: { label: automatic ? `Retry Scheduled - ${reason}` : `${recoveryKind} Scheduled`, status: "ready", iconKey: "rotate" },
	};
}

function failedRecoveryDescription(trigger: string, recoveryKind: string): string {
	if (trigger === "restart_resume") return "Kingdom could not finish this step after resuming it.";
	if (trigger === "restart_rerun") return "Kingdom could not finish this step after running it again.";
	return `This step did not complete after the ${recoveryKind.toLowerCase()}.`;
}

function scheduledRecoveryDescription(recovery: RecoveryLike, recoveryKind: string): string {
	if (recovery.trigger === "restart_resume") return "Kingdom stopped while this step was running, so it resumes the step from where it stopped.";
	if (recovery.trigger === "restart_rerun") return "Kingdom stopped while this step was running, so it runs the step again.";
	if (recovery.trigger !== "automatic_retry") return `This step is queued for the ${recoveryKind.toLowerCase()}.`;
	if (recovery.reason_code === "llm_rate_limited") return `The provider rate limit was reached. Kingdom will retry this step at ${recovery.scheduled_at}.`;
	if (recovery.reason_code === "timeout") return `This step timed out before work began. Kingdom will retry it at ${recovery.scheduled_at}.`;
	return `Kingdom will retry this step at ${recovery.scheduled_at}.`;
}

function presentStatus(status: string, handoffState?: RunExecution["handoff_state"]): Omit<RunNodeExecutionPresentation, "status" | "currentAttemptLabel" | "historicalAttemptLabel"> {
	if (status === "paused") {
		return {
			tone: "paused", iconKey: "alert", heading: "Step Paused",
			description: handoffState === "workspace_restore_failed"
				? "Kingdom stopped the previous attempt but could not restore the trusted workspace."
				: "Kingdom is waiting for the previous attempt to stop before starting the retry.",
			announcement: { role: "status", ariaLive: "polite" },
		};
	}
	if (status === "verifying") {
		return {
			tone: "running",
			iconKey: "activity",
			heading: "Verifying",
			description: "Kingdom is still confirming the final result for this step.",
			announcement: { role: "status", ariaLive: "polite" },
		};
	}
	if (status === "running" || status === "starting") {
		return { tone: "running", iconKey: "activity", heading: "In Progress", description: "This step is still running." };
	}
	if (status === "queued" || status === "pending" || status === "ready") {
		return { tone: "ready", iconKey: "play", heading: "Queued", description: "This step is queued to start." };
	}
	return { tone: status === "succeeded" ? "succeeded" : status === "cancelled" ? "cancelled" : "neutral", iconKey: status === "succeeded" ? "check" : "activity", heading: status === "succeeded" ? "Succeeded" : status === "cancelled" ? "Cancelled" : "Waiting", description: status === "succeeded" ? "This step completed." : status === "cancelled" ? "This step stopped before completion." : "This step is waiting for workflow progress." };
}

function failureFromExecution(execution?: Pick<RunExecution, "failure_code" | "failure_text"> | null): RunExecutionFailure | undefined {
	if (!execution?.failure_code || !execution.failure_text) return undefined;
	return { code: execution.failure_code, classification: "unknown", category: "runtime", retryable: false, operator_text: execution.failure_text };
}

/**
 * What the operator reads about a failure code: the reason a retry names in
 * the timeline, and, for a failure that leaves the step failed, a heading and
 * the advice that can help. A run's model and Work Order are fixed once it
 * starts, so advice that needs another of either starts a new run.
 */
const failureCopy: Record<string, { reason?: string; heading?: string; action?: string }> = {
	llm_rate_limited: { reason: "Rate Limit" },
	timeout: { reason: "Timeout" },
	llm_content_filtered: {
		reason: "Content Policy",
		heading: "Blocked by Content Policy",
		action: "Rerun this step to start over. If the provider flags it again, start a new run with a reworded Work Order or another model.",
	},
	llm_usage_limit_reached: {
		heading: "Usage Limit Reached",
		action: "Restore provider capacity, then resume or rerun this step, or start a new run with another model.",
	},
	llm_authentication_failed: {
		heading: "Sign-In Required",
		action: "Sign in to the provider again in OpenCode, then resume or rerun this step.",
	},
};

function failureDetail(failure: RunExecutionFailure): string {
	return `${failure.classification.replaceAll("_", " ")} (${failure.code})`;
}

function recoveryReasonLabel(reasonCode: string): string {
	return failureCopy[reasonCode]?.reason ?? reasonCode.replaceAll("_", " ").replace(/\b\w/g, (letter) => letter.toUpperCase());
}

function requiredAction(code: string): string {
	return `Required Action: ${failureCopy[code]?.action ?? "Resolve the issue, then resume or rerun this step."}`;
}

function attemptLabels(): Pick<RunNodeExecutionPresentation, "currentAttemptLabel" | "historicalAttemptLabel"> {
	return { currentAttemptLabel: "Current Attempt", historicalAttemptLabel: "Historical Attempt" };
}

function presentRetryRelationship(relationship: RunAttemptRetryRelationship): string {
	const direction = relationship.direction === "source" ? "Recovery from this attempt" : "Recovery to this attempt";
	const trigger = relationship.trigger === "automatic_retry" ? "Automatic retry" : recoveryKindLabel(relationship.trigger);
	return `${direction}: ${trigger}${relationship.retry_max > 0 ? ` ${relationship.retry_index}/${relationship.retry_max}` : ""}`;
}

type RecoveryKindLabel = "Manual Retry" | "Manual Rerun" | "Manual Resume" | "Resume After Restart" | "Rerun After Restart";

// Historical manual Retry records keep their original label.
function recoveryKindLabel(trigger: string): RecoveryKindLabel {
	if (trigger === "restart_resume") return "Resume After Restart";
	if (trigger === "restart_rerun") return "Rerun After Restart";
	if (trigger === "operator_resume") return "Manual Resume";
	if (trigger === "operator_rerun") return "Manual Rerun";
	return "Manual Retry";
}
