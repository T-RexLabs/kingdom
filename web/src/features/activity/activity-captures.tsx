import { useMemo, type ReactNode } from "react";
import { useRunCaptures } from "@/api/hooks-captures";
import { ActivityCapturesContext } from "./activity-capture-model";

/** Gives an attempt's activity rows the screenshots its agent took. */
export function ActivityCapturesProvider({ runId, attemptId, children }: { runId: string; attemptId: string | null; children: ReactNode }) {
  const captures = useRunCaptures(runId);
  const ofAttempt = useMemo(
    () => (attemptId ? (captures.data?.captures ?? []).filter((capture) => capture.attempt_id === attemptId) : []),
    [captures.data, attemptId],
  );
  return <ActivityCapturesContext value={ofAttempt}>{children}</ActivityCapturesContext>;
}
