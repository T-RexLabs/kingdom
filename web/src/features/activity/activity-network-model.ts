import { createContext, use } from "react";
import type { NetworkHost } from "@/api/hooks-network";
import type { ActivityItem } from "./activity-view";

/** The hosts one run attempt's commands asked for. */
export const ActivityNetworkContext = createContext<NetworkHost[]>([]);

/** The hosts a shell row's command asked for, refused first. */
export function useActivityNetwork(item: ActivityItem): NetworkHost[] {
  const hosts = use(ActivityNetworkContext);
  if (item.kind !== "tool" || item.toolName !== "shell" || !item.toolCallId) return [];
  return hosts.filter((host) => host.call_id === item.toolCallId);
}

/** A command that finished, whose hosts are now listed. */
export function isCommandFinished(item: ActivityItem): boolean {
  return item.kind === "tool" && item.toolName === "shell" && (item.toolStatus === "completed" || item.toolStatus === "failed" || item.toolStatus === "error");
}

/** "1 Host Blocked" or "3 Hosts Blocked", or nothing when none was. */
export function blockedHostsLabel(hosts: NetworkHost[]): string | undefined {
  const blocked = hosts.filter((host) => host.outcome === "refused").length;
  if (blocked === 0) return undefined;
  return `${blocked} ${blocked === 1 ? "Host" : "Hosts"} Blocked`;
}
