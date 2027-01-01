import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "./client";
import type { MutationWithValue } from "./hooks-types";
import type { components } from "./schema";

export type AllowedHost = components["schemas"]["AllowedHost"];
type AllowedHostList = components["schemas"]["AllowedHostList"];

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
