import { skipToken, useQuery } from "@tanstack/react-query";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import { apiFetch } from "./client";
import { runQueryKeys } from "./hooks-runs";
import type { ShowcaseListResponse } from "./hooks-types";
import { manualRefetchQueryOptions } from "./query-freshness";

/** What showcases belong to: a run, or a planning session's planner chat. */
export type ShowcaseScope = { kind: "run"; runId: string } | { kind: "planning"; sessionId: string };

const NO_SHOWCASES_KEY = ["showcases", "__none__"] as const;

export function showcasesQueryKey(scope: ShowcaseScope) {
  return scope.kind === "run" ? runQueryKeys.showcases(scope.runId) : plannerKeys.showcases(scope.sessionId);
}

/**
 * A run's or a planning session's showcases, oldest first, or none without a
 * scope. The list changes only when an agent publishes, and the run and
 * planner streams refetch it then, so it is never refetched on a timer.
 */
export function useShowcases(scope: ShowcaseScope | null) {
  return useQuery({
    queryKey: scope ? showcasesQueryKey(scope) : NO_SHOWCASES_KEY,
    queryFn: scope
      ? () => apiFetch<ShowcaseListResponse>(scope.kind === "run" ? `/runs/${scope.runId}/showcases` : `/planning-sessions/${scope.sessionId}/showcases`)
      : skipToken,
    ...manualRefetchQueryOptions,
    // A page opened again reconciles what was published while it was away.
    refetchOnMount: true,
  });
}
