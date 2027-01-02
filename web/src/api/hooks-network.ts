import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "./client";
import { runQueryKeys } from "./hooks-runs";
import { plannerKeys } from "@/features/work-orders/planner-query-keys";
import { manualRefetchQueryOptions } from "./query-freshness";
import type { MutationWithValue } from "./hooks-types";
import type { components } from "./schema";

export type AllowedHost = components["schemas"]["AllowedHost"];
type AllowedHostList = components["schemas"]["AllowedHostList"];
export type NetworkHost = components["schemas"]["NetworkHost"];
type NetworkHostList = components["schemas"]["NetworkHostList"];

export const networkKeys = {
  allowedHosts: ["network", "allowed-hosts"] as const,
};

/** The hosts every run and planner chat may reach beyond its Internet Access. */
export function useAllowedHosts() {
  return useQuery({
    queryKey: networkKeys.allowedHosts,
    queryFn: () => apiFetch<AllowedHostList>("/network/allowed-hosts"),
  });
}

/** Adds a host as people write it; the server stores its canonical entry. */
export function useAddAllowedHost() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ value, key }: MutationWithValue<string>) =>
      apiFetch<AllowedHost>("/network/allowed-hosts", {
        method: "POST",
        headers: { "Idempotency-Key": key },
        body: JSON.stringify({ host: value }),
      }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: networkKeys.allowedHosts }),
  });
}

export function useRemoveAllowedHost() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ value, key }: MutationWithValue<string>) =>
      apiFetch<void>(`/network/allowed-hosts/${encodeURIComponent(value)}`, {
        method: "DELETE",
        headers: { "Idempotency-Key": key },
      }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: networkKeys.allowedHosts }),
  });
}

/**
 * The hosts a planning session's planner's page calls asked for. The
 * planner's turn refetches the list when one of its page calls ends.
 */
export function usePlanningSessionNetworkHosts(sessionId: string | null) {
  return useQuery({
    queryKey: sessionId ? plannerKeys.network(sessionId) : ["network", "__none__"],
    queryFn: sessionId ? () => apiFetch<NetworkHostList>(`/planning-sessions/${sessionId}/network`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}

/**
 * The hosts a run's commands asked for and what became of each. The list
 * changes only when a command finishes, and the run's stream refetches it
 * then, so it is never refetched on a timer.
 */
export function useRunNetworkHosts(runId: string | null) {
  return useQuery({
    queryKey: runId ? runQueryKeys.network(runId) : ["network", "__none__"],
    queryFn: runId ? () => apiFetch<NetworkHostList>(`/runs/${runId}/network`) : skipToken,
    ...manualRefetchQueryOptions,
    refetchOnMount: true,
  });
}
