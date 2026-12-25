import { externalSourceFailureGuidance } from "@/features/connections/external-source-status";
import type { PlanningExternalSource } from "./use-planning-source-writes";

export type SourceAttention = "unreadable" | "update";

/** What a linked issue needs from the person, if anything. A source Kingdom can no longer read outranks an update. */
export function attentionFor(status: string, updateAvailable: boolean): SourceAttention | null {
  if (externalSourceFailureGuidance(status)) return "unreadable";
  return updateAvailable ? "update" : null;
}

export function sourceAttention(source: PlanningExternalSource): SourceAttention | null {
  return attentionFor(source.status, source.latest_snapshot_id !== (source.active_snapshot_id ?? source.used_snapshot_id));
}
