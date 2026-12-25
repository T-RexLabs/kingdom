import { Loader2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Modal, ModalFooter } from "@/components/ui/modal-shell";
import { ExternalSourceComparison } from "@/features/connections/external-source-comparison";
import { sourceLabel, type PlanningExternalSource, type PlanningSourceWrites } from "./use-planning-source-writes";

/** Explicit comparison separates fetching a source from adopting it. */
export function PlanningSourceUpdateReview({
  recoveryNotice,
  source,
  writes,
  onClose,
  onAdopted,
}: {
  recoveryNotice?: ReactNode;
  source: PlanningExternalSource;
  writes: PlanningSourceWrites;
  onClose: () => void;
  onAdopted: () => Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const activeSnapshotID = source.active_snapshot_id ?? source.used_snapshot_id;

  const adopt = async () => {
    setBusy(true);
    setError("");
    try {
      await writes.mutate("adopt", source);
      await onAdopted();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "Could not adopt the latest GitHub source");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title="Review Source Update"
      caption={sourceLabel(source)}
      description="Adopting uses the refreshed issue in future planner operations. Messages already sent keep the source they were sent with."
      size="md"
      footer={
        <ModalFooter>
          <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button type="button" onClick={() => void adopt()} disabled={busy || writes.hasPendingRecovery}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
            Adopt Update
          </Button>
        </ModalFooter>
      }
    >
      <ExternalSourceComparison baselineId={activeSnapshotID} candidateId={source.latest_snapshot_id} />
      {recoveryNotice}
      {error ? (
        <p role="alert" className="mt-3 text-xs text-status-failed">
          {error}
        </p>
      ) : null}
    </Modal>
  );
}
