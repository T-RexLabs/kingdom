import { useMemo, useState, type ReactNode } from "react";
import { usePlanningSessionCaptures, useRunCaptures } from "@/api/hooks-captures";
import type { Capture } from "@/api/hooks-types";
import { ActivityCapturesContext } from "./activity-capture-model";
import { CaptureLightbox } from "./capture-lightbox";

/**
 * Gives activity rows the screenshots taken in them, and holds the one open
 * full size, which stays open while the rows scroll.
 */
function ActivityCapturesProvider({ captures, children }: { captures: Capture[]; children: ReactNode }) {
  const [opened, setOpened] = useState<Capture | null>(null);
  const value = useMemo(() => ({ captures, open: setOpened }), [captures]);
  return (
    <ActivityCapturesContext value={value}>
      {children}
      {opened && <CaptureLightbox captures={captures} initial={opened} onClose={() => setOpened(null)} />}
    </ActivityCapturesContext>
  );
}

/** The screenshots a run attempt's agent took, for its activity rows. */
export function AttemptCaptures({ runId, attemptId, children }: { runId: string; attemptId: string | null; children: ReactNode }) {
  const list = useRunCaptures(runId).data?.captures;
  const captures = useMemo(() => (attemptId ? (list ?? []).filter((capture) => capture.attempt_id === attemptId) : []), [list, attemptId]);
  return <ActivityCapturesProvider captures={captures}>{children}</ActivityCapturesProvider>;
}

/** The screenshots a planning session's planner took of runs' pages, for its chat's activity rows. */
export function PlanningSessionCaptures({ sessionId, children }: { sessionId: string | null; children: ReactNode }) {
  const list = usePlanningSessionCaptures(sessionId).data?.captures;
  const captures = useMemo(() => list ?? [], [list]);
  return <ActivityCapturesProvider captures={captures}>{children}</ActivityCapturesProvider>;
}
