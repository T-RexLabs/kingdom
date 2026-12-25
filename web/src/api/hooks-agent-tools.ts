import { useQuery } from "@tanstack/react-query";
import { apiFetch } from "./client";
import type { components } from "./schema";

export type AgentTools = components["schemas"]["AgentTools"];

/** The host folders agents' shell commands can run tools from. Kingdom reads
 * them once when it starts, so the answer never changes while it runs. */
export function useAgentTools() {
  return useQuery({
    queryKey: ["agent-tools"],
    queryFn: () => apiFetch<AgentTools>("/agent-tools"),
    staleTime: Infinity,
  });
}
