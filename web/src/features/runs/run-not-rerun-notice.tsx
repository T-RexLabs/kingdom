import type { RunNodeAttemptHistoryItem } from "@/api/hooks";
import { useRunExecution } from "@/api/hooks-runs";
import { RunFinalResponse } from "./run-conversation";
import { notRerunDescription } from "./run-execution-presentation";

/** The attempt this step last ran before attempt, whatever its verdict. */
function lastRunAttemptBefore(attempts: RunNodeAttemptHistoryItem[], attempt: number): RunNodeAttemptHistoryItem | undefined {
  return attempts
    .filter((item) => item.attempt < attempt && !item.not_rerun && (item.status === "succeeded" || item.status === "failed"))
    .sort((left, right) => right.attempt - left.attempt)[0];
}

/**
 * A review or validation attempt Kingdom settled without running, because the
 * step had used all its rounds or the Operator continued without it. It shows
 * the step's last response, which the builder worked on afterwards.
 */
export function RunNotRerunNotice({
  runId,
  attempts,
  attempt,
  cause,
}: {
  runId: string;
  attempts: RunNodeAttemptHistoryItem[];
  attempt: number;
  cause: NonNullable<RunNodeAttemptHistoryItem["not_rerun"]>;
}) {
  const previous = lastRunAttemptBefore(attempts, attempt);
  const previousDetail = useRunExecution(runId, previous?.attempt_id);
  return (
    <section aria-label="Not rerun" className="space-y-2 py-5">
      <p className="text-sm text-foreground-muted">
        {notRerunDescription(cause)}
        {previous
          ? ` Its last response, from attempt ${previous.attempt}, is below. Changes made after it haven't been checked.`
          : " Changes made after its last round haven't been checked."}
      </p>
      {previousDetail.isLoading && (
        <p className="text-xs text-foreground-muted">Loading the last response…</p>
      )}
      {previousDetail.isError && (
        <p role="alert" className="text-xs text-status-failed">
          The last response could not be loaded.{" "}
          <button type="button" className="min-h-9 underline" onClick={() => void previousDetail.refetch()}>
            Retry Response
          </button>
        </p>
      )}
      <RunFinalResponse detail={previousDetail.data} />
    </section>
  );
}
