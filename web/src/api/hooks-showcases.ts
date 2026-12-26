import { useQuery } from "@tanstack/react-query";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import { apiFetch } from "./client";
import { runQueryKeys } from "./hooks-runs";
import type { ShowcaseListResponse } from "./hooks-types";
import { manualRefetchQueryOptions } from "./query-freshness";

/** What showcases belong to: a run, or a planning session's planner chat. */
export type ShowcaseScope = { kind: "run"; runId: string } | { kind: "planning"; sessionId: string };

export function showcasesQueryKey(scope: ShowcaseScope) {
  return scope.kind === "run" ? runQueryKeys.showcases(scope.runId) : plannerKeys.showcases(scope.sessionId);
}

/**
 * A run's or a planning session's showcases, oldest first. The list changes
 * only when an agent publishes, and the run and planner streams refetch it
 * then, so it is never refetched on a timer.
 */
export function useShowcases(scope: ShowcaseScope) {
  const path = scope.kind === "run" ? `/runs/${scope.runId}/showcases` : `/planning-sessions/${scope.sessionId}/showcases`;
  return useQuery({
    queryKey: showcasesQueryKey(scope),
    queryFn: () => apiFetch<ShowcaseListResponse>(path),
    ...manualRefetchQueryOptions,
    // A page opened again reconciles what was published while it was away.
    refetchOnMount: true,
  });
}
