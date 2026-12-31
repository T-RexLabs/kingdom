import { skipToken, useQuery } from "@tanstack/react-query";
import { API_BASE, apiFetch } from "./client";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import { runQueryKeys } from "./hooks-runs";
import type { Capture, CaptureListResponse } from "./hooks-types";
import { manualRefetchQueryOptions } from "./query-freshness";

const NO_CAPTURES_KEY = ["captures", "__none__"] as const;

/**
 * A run's screenshots, oldest first, or none without a run. The list changes
 * only when an agent takes one, and the run's stream refetches it then, so it
 * is never refetched on a timer.
 */
export function useRunCaptures(runId: string | null) {
  return useQuery({
    queryKey: runId ? runQueryKeys.captures(runId) : NO_CAPTURES_KEY,
    queryFn: runId ? () => apiFetch<CaptureListResponse>(`/runs/${runId}/captures`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/**
 * The screenshots a planning session's planner took of runs' pages, oldest
 * first, or none without a session. The planner's stream refetches the list
 * when it takes one.
 */
export function usePlanningSessionCaptures(sessionId: string | null) {
  return useQuery({
    queryKey: sessionId ? plannerKeys.captures(sessionId) : plannerKeys.pendingCaptures(),
    queryFn: sessionId ? () => apiFetch<CaptureListResponse>(`/planning-sessions/${sessionId}/captures`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/** Where the browser loads a screenshot's image. */
export function captureImageUrl(capture: Capture) {
  return `${API_BASE}${capture.url}`;
}
