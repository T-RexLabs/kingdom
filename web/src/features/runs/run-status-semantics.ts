import type { NotRerunCause, TimelineEvent } from "@/api/hooks";
import type { RunStatusTone } from "./run-detail-tones";

export type AttemptEventIconKey = "activity" | "play" | "check" | "x" | "rotate" | "alert";

const REWORK_REASON_CODES = new Set(["execution_review_rework", "validation_gate_rework"]);

// Kingdom records these when a review or validation gate is settled without
// running again: it used all its rounds, or the Operator continued without it.
const NOT_RERUN_REASONS: Record<string, { label: string; cause: NotRerunCause }> = {
	execution_review_cap_auto_succeeded: { label: "Review Not Rerun, Limit Reached", cause: "limit_reached" },
	validation_gate_cap_auto_succeeded: { label: "Validation Not Rerun, Limit Reached", cause: "limit_reached" },
	execution_review_operator_continued: { label: "Continued Without Review", cause: "operator_continued" },
	validation_gate_operator_continued: { label: "Continued Without Validation", cause: "operator_continued" },
};
const NOT_RERUN_LABELS = new Set(Object.values(NOT_RERUN_REASONS).map((reason) => reason.label));

export function notRerunReasonLabel(reasonCode?: string | null): string | undefined {
	return NOT_RERUN_REASONS[normalizedToken(reasonCode)]?.label;
}

export function notRerunCauseOfReasonCode(reasonCode?: string | null): NotRerunCause | undefined {
	return NOT_RERUN_REASONS[normalizedToken(reasonCode)]?.cause;
}

export function normalizedRunStatusTone(state: unknown): RunStatusTone | undefined {
	switch (normalizedToken(state)) {
		case "starting":
		case "running":
		case "failed":
		case "succeeded":
		case "ready":
		case "pending":
		case "blocked":
		case "cancelled":
		case "skipped":
		case "rework":
		case "not_rerun":
		case "awaiting_decision":
			return normalizedToken(state) as RunStatusTone;
		case "paused":
			return "paused";
		default:
			return undefined;
	}
}

export function isReworkReasonCode(reasonCode?: string | null): boolean {
	return REWORK_REASON_CODES.has(normalizedToken(reasonCode));
}

export function isExecutionReworkOutcome(outcome?: { failure_code?: string | null; output_verdict?: string | null } | null): boolean {
	if (!outcome) {
		return false;
	}
	return normalizedToken(outcome.output_verdict) === "rework" || isReworkReasonCode(outcome.failure_code);
}

export function executionDisplayStatus(outcome?: { status?: string | null; failure_code?: string | null; output_verdict?: string | null; not_rerun?: string | null } | null): string {
	if (outcome?.not_rerun) {
		return "not_rerun";
	}
	const status = typeof outcome?.status === "string" ? outcome.status.trim() : "";
	if (status.toLowerCase() === "failed" && isExecutionReworkOutcome(outcome)) {
		return "rework";
	}
	return status || "pending";
}

export function isQueuedExecutionStatus(status?: string | null): boolean {
	switch (normalizedToken(status)) {
		case "queued":
		case "pending":
			return true;
		default:
			return false;
	}
}

export function isBlockedExecutionStatus(status?: string | null): boolean {
	const normalized = normalizedToken(status);
	return normalized === "blocked" || normalized === "paused";
}

export function isActiveExecutionStatus(status?: string | null): boolean {
	switch (normalizedToken(status)) {
		case "starting":
		case "running":
		case "verifying":
			return true;
		default:
			return false;
	}
}

export function isActiveProviderBackedExecution(execution?: {
	status?: string | null;
	execution_mode?: string | null;
	progress_reason_code?: string | null;
} | null): boolean {
	return execution?.execution_mode === "provider_backed" && (isActiveExecutionStatus(execution.status) ||
		(isQueuedExecutionStatus(execution.status) && isPreLaunchProgressReasonCode(execution.progress_reason_code)));
}

export function isCurrentActivityExecutionStatus(status?: string | null): boolean {
	return isQueuedExecutionStatus(status) || isActiveExecutionStatus(status) || isBlockedExecutionStatus(status);
}

function isPreLaunchProgressReasonCode(reasonCode?: string | null): boolean {
	switch (normalizedToken(reasonCode)) {
		case "preparation_admitted":
		case "workspace_preparing":
		case "workspace_prepared":
		case "provider_launching":
			return true;
		default:
			return false;
	}
}

export function liveExecutionLabel(
	reasonCode?: string,
	eventType?: string,
	nodeState?: string,
): string | undefined {
	switch ((reasonCode ?? "").trim()) {
		case "preparation_admitted":
			return "Preparation Queued";
		case "workspace_preparing":
			return "Preparing Workspace";
		case "workspace_prepared":
			return "Workspace prepared";
		case "provider_launching":
			return "Launching";
		case "provider_invoked":
			return "Provider running";
		case "runtime_completion_observation":
			return "Completion observed";
		case "runtime_observation":
			return "Runtime observation";
	}
		switch ((eventType ?? "").trim()) {
			case "attempt.started":
				return "Execution started";
			case "node.state_changed":
				switch ((nodeState ?? "").trim()) {
					case "starting":
						return "Launching";
					case "running":
						return "Execution started";
					case "blocked":
						return "Blocked";
					default:
						return undefined;
				}
		case "attempt.retry_queued":
			return "Retry queued";
		case "attempt.retry_scheduled":
			return "Retry scheduled";
		case "attempt.rerun_queued":
			return "Rerun queued";
		case "attempt.resume_queued":
			return "Resume queued";
		case "attempt.final_rework_queued":
			return "Final Governance Rework Queued";
		case "attempt.failed":
			return "Execution failed";
		case "attempt.succeeded":
			return "Execution succeeded";
		case "attempt.cancelled":
			return "Execution cancelled";
		case "attempt.progress":
			return "Execution update";
		default:
			return undefined;
	}
}

export function attemptEventIconKey(event: Pick<TimelineEvent, "event_type" | "reason_code" | "payload_json">): AttemptEventIconKey | undefined {
	if (isReworkTimelineEvent(event)) {
		return "rotate";
	}
		switch (normalizedToken(event.event_type)) {
			case "attempt.started":
				return "play";
		case "attempt.succeeded":
			return "check";
		case "attempt.failed":
		case "attempt.cancelled":
			return "x";
		case "attempt.retry_scheduled":
		case "attempt.retry_queued":
		case "attempt.rerun_queued":
		case "attempt.resume_queued":
		case "attempt.final_rework_queued":
			return "rotate";
			case "attempt.timeout_warning":
			case "attempt.recovery_blocked":
				return "alert";
			case "attempt.progress":
				return isPreLaunchProgressReasonCode(event.reason_code) ? "play" : "activity";
			default:
				return undefined;
		}
}

export function attemptEventLabelFragment(event: Pick<TimelineEvent, "event_type" | "reason_code" | "payload_json">): string | undefined {
	if (isReworkTimelineEvent(event)) {
		return undefined;
	}
	const nodeState = readPayloadField(event.payload_json, "state");
	const liveLabel = liveExecutionLabel(
		event.reason_code,
		event.event_type,
		typeof nodeState === "string" ? nodeState : undefined,
	);
		switch (normalizedToken(event.event_type)) {
			case "attempt.started":
				return "started";
		case "attempt.succeeded":
			return "succeeded";
		case "attempt.failed":
			return "failed";
		case "attempt.cancelled":
			return "cancelled";
		case "attempt.retry_scheduled":
			return "retry scheduled";
		case "attempt.retry_queued":
			return "retry queued";
		case "attempt.rerun_queued":
			return "rerun queued";
		case "attempt.resume_queued":
			return "resume queued";
		case "attempt.final_rework_queued":
			return "final governance rework queued";
		case "attempt.progress":
			return liveLabel ?? "execution update";
		case "attempt.timeout_warning":
			return "approaching timeout";
		case "attempt.recovery_blocked":
			return "recovery blocked";
		default:
			return undefined;
	}
}

export function isReworkTimelineEvent(event?: Pick<TimelineEvent, "event_type" | "reason_code"> | null): boolean {
	return normalizedToken(event?.event_type) === "attempt.failed" && isReworkReasonCode(event?.reason_code);
}

export function reworkRequestLabel(reasonCode?: string | null): string {
	switch (normalizedToken(reasonCode)) {
		case "execution_review_rework":
			return "Review requested rework";
		case "validation_gate_rework":
			return "Validation requested rework";
		default:
			return "Rework requested";
	}
}

export function badgeToneForLabel(label: string | undefined, fallbackTone: RunStatusTone): RunStatusTone {
	return NOT_RERUN_LABELS.has((label ?? "").trim()) ? "not_rerun" : fallbackTone;
}

	export function timelineEventTone(event: Pick<TimelineEvent, "event_type" | "reason_code" | "payload_json">): RunStatusTone {
	if (isReworkTimelineEvent(event)) {
		return "rework";
	}
	if (normalizedToken(event.event_type) === "attempt.progress" && ["preparation_admitted", "workspace_preparing"].includes(normalizedToken(event.reason_code))) {
		return "ready";
	}
	if (normalizedToken(event.event_type) === "attempt.progress" && isPreLaunchProgressReasonCode(event.reason_code)) {
		return "starting";
	}
	const attemptIcon = attemptEventIconKey(event);
	if (attemptIcon) {
		switch (attemptIcon) {
			case "play":
			case "activity":
				return "running";
			case "check":
				return "succeeded";
			case "x":
				return normalizedToken(event.event_type) === "attempt.cancelled" ? "cancelled" : "failed";
			case "rotate":
				return normalizedToken(event.event_type) === "attempt.retry_queued" || normalizedToken(event.event_type) === "attempt.rerun_queued" || normalizedToken(event.event_type) === "attempt.resume_queued" || normalizedToken(event.event_type) === "attempt.final_rework_queued"
					? "ready"
					: "blocked";
			case "alert":
				return "blocked";
		}
	}

	switch (normalizedToken(event.event_type)) {
		case "approval.recorded":
			return "succeeded";
		case "escalation.raised":
			return "failed";
		case "node.state_changed":
			return normalizedRunStatusTone(readPayloadField(event.payload_json, "state")) ?? "neutral";
		case "run.state_changed": {
			const action = normalizedToken(readPayloadField(event.payload_json, "action"));
			if (action === "cancel") {
				return "cancelled";
			}
			const status = normalizedToken(readPayloadField(event.payload_json, "status"));
			if (status === "running") {
				return "running";
			}
			if (status === "cancelled") {
				return "cancelled";
			}
			if (status === "failed") {
				return "failed";
			}
			if (status === "succeeded" || status === "completed") {
				return "succeeded";
			}
			return "neutral";
		}
		default:
			return "neutral";
	}
}

function normalizedToken(value: unknown): string {
	return typeof value === "string" ? value.trim().toLowerCase() : "";
}

function readPayloadField(payload: TimelineEvent["payload_json"], key: string): unknown {
	if (!payload || typeof payload !== "object") {
		return undefined;
	}
	return (payload as Record<string, unknown>)[key];
}
