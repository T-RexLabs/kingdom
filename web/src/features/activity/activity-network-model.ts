import { createContext, use } from "react";
import type { NetworkHost } from "@/api/hooks-network";
import type { ActivityItem } from "./activity-view";

/** The hosts one run attempt's commands and pages asked for. */
export const ActivityNetworkContext = createContext<NetworkHost[]>([]);

/** The hosts a command's or page call's row asked for, refused first. */
export function useActivityNetwork(item: ActivityItem): NetworkHost[] {
  const hosts = use(ActivityNetworkContext);
  if (item.kind !== "tool" || !item.toolCallId || !(item.toolName === "shell" || item.toolName?.startsWith("page_"))) return [];
  return hosts.filter((host) => host.call_id === item.toolCallId);
}

/** A command or page call that ended, whose hosts are now listed. */
export function isNetworkCallEnded(item: ActivityItem): boolean {
  const name = item.toolName ?? "";
  return item.kind === "tool" && (name === "shell" || name.startsWith("page_")) && (item.toolStatus === "completed" || item.toolStatus === "failed" || item.toolStatus === "error");
}

/** "1 Host Blocked" or "3 Hosts Blocked", or nothing when none was. */
export function blockedHostsLabel(hosts: NetworkHost[]): string | undefined {
  const blocked = hosts.filter((host) => host.outcome === "refused").length;
  if (blocked === 0) return undefined;
  return `${blocked} ${blocked === 1 ? "Host" : "Hosts"} Blocked`;
}
