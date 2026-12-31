import { useMemo, useState, type ReactNode } from "react";
import { useRunCaptures } from "@/api/hooks-captures";
import type { Capture } from "@/api/hooks-types";
import { ActivityCapturesContext } from "./activity-capture-model";
import { CaptureLightbox } from "./capture-lightbox";

/**
 * Gives an attempt's activity rows the screenshots its agent took, and holds
 * the one open full size, which stays open while the rows scroll.
 */
export function ActivityCapturesProvider({ runId, attemptId, children }: { runId: string; attemptId: string | null; children: ReactNode }) {
  const captures = useRunCaptures(runId);
  const [opened, setOpened] = useState<Capture | null>(null);
  const ofAttempt = useMemo(
    () => (attemptId ? (captures.data?.captures ?? []).filter((capture) => capture.attempt_id === attemptId) : []),
    [captures.data, attemptId],
  );
  const value = useMemo(() => ({ captures: ofAttempt, open: setOpened }), [ofAttempt]);
  return (
    <ActivityCapturesContext value={value}>
      {children}
      {opened && <CaptureLightbox captures={ofAttempt} initial={opened} onClose={() => setOpened(null)} />}
    </ActivityCapturesContext>
  );
}
