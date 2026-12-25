import { externalSourceFailureGuidance } from "@/features/connections/external-source-status";
import type { PlanningExternalSource } from "./use-planning-source-writes";

export type SourceAttention = "unreadable" | "update";

/** What a linked issue needs from the person, if anything. A source Kingdom can no longer read outranks an update. */
export function sourceAttention(source: PlanningExternalSource): SourceAttention | null {
  if (externalSourceFailureGuidance(source.status)) return "unreadable";
  const active = source.active_snapshot_id ?? source.used_snapshot_id;
  return source.latest_snapshot_id !== active ? "update" : null;
}
