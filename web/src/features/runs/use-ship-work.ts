import { useEffect, useState } from "react";
import { usePendingGovernanceRuns, useRuns } from "@/api/hooks";
import type { ShipWork } from "@/ludicrous/sea/work";
import { pendingDecisionStage } from "./manual-governance-state";

/** How long a Mission counts as just home after it succeeds (ms). */
const SHIPPED_FOR_MS = 60_000;
/**
 * How many of the latest Missions to succeed to look among for one just home. The list is in the order they were
 * started, so one that ran long finishes behind those started after it: it's found unless this many of those have
 * succeeded too.
 */
const SHIPPED_AMONG = 10;

/**
 * What all the crew's Missions are up to, for the sea strip (ludicrous/sea/work.ts), from the collections the run
 * stream already keeps fresh: one waiting for your decision (by the governance notifier's own rule), else one that
 * succeeded within the last minute, else any running, else resting.
 */
export function useShipWork(): ShipWork {
  const pending = usePendingGovernanceRuns().data?.items ?? [];
  const succeeded = useRuns({ stateFilter: "succeeded", limit: SHIPPED_AMONG });
  const running = useRuns({ stateFilter: "running", limit: 1 }).data?.items.length ?? 0;
  const home = Math.max(0, ...(succeeded.data?.items ?? []).map((run) => Date.parse(run.updated_at)));
  const shippedUntil = home && home + SHIPPED_FOR_MS;
  // A Mission is just home until its minute is up, counted from the later of when this last looked and when its news
  // arrived (so news that comes late, as after a hidden tab, is never taken for fresh).
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const left = shippedUntil - Date.now();
    if (left <= 0) return;
    const timer = setTimeout(() => setNow(Date.now()), left);
    return () => clearTimeout(timer);
  }, [shippedUntil]);

  if (pending.some((run) => pendingDecisionStage(run) !== null)) return "waiting";
  if (shippedUntil > Math.max(now, succeeded.dataUpdatedAt)) return "shipped";
  if (running > 0) return "working";
  return "resting";
}
