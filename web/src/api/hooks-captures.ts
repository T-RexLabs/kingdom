import { skipToken, useQuery } from "@tanstack/react-query";
import { API_BASE, apiFetch } from "./client";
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

/** Where the browser loads a screenshot's image. */
export function captureImageUrl(capture: Capture) {
  return `${API_BASE}${capture.url}`;
}
