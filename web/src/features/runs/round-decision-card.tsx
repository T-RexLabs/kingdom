import { useState } from "react";
import { CheckCircle2, Gavel, RotateCw, XCircle } from "lucide-react";
import type { CreateRoundDecisionRequest, RoundDecisionGate, RunDetailSummary } from "@/api/hooks";
import { useCreateRoundDecision, useRunExecution } from "@/api/hooks-runs";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useRecoverableMutation } from "@/lib/use-recoverable-mutation";
import { RunFinalResponse } from "./run-conversation";
import { runStatusBannerClass } from "./run-detail-tones";

type Decision = CreateRoundDecisionRequest["decision"];

const GATE_LABELS: Record<RoundDecisionGate, string> = {
  execution_review: "Review",
  validation_gates: "Validation",
};

/**
 * The Operator's choice when a review or validation has used all its rounds
 * under Stop and Ask Me: continue without it, give it one more round, or stop
 * the run.
 */
export function RoundDecisionCard({
  run,
  onStopRun,
}: {
  run: Pick<RunDetailSummary, "run_id" | "awaiting_round_decision" | "round_decision">;
  onStopRun: () => void;
}) {
  const gate = run.round_decision?.gate ?? run.awaiting_round_decision;
  const decision = useCreateRoundDecision(run.run_id);
  const recoverableDecision = useRecoverableMutation(
    "round-decision",
    (body: CreateRoundDecisionRequest, key) => decision.mutateAsync({ body, key }),
    run.run_id,
  );
  const [pending, setPending] = useState<Decision | null>(null);
  if (!gate) {
    return null;
  }
  const gateLabel = GATE_LABELS[gate];
  const rounds = run.round_decision?.rounds;
  const retrying = recoverableDecision.pendingRequest?.decision ?? null;

  const decide = async (choice: Decision) => {
    setPending(choice);
    try {
      await recoverableDecision.mutateAsync({ decision: choice });
    } catch {
      // surfaced through the mutation error below
    } finally {
      setPending(null);
    }
  };
  const label = (choice: Decision, text: string) => (retrying === choice ? `Retry ${text}` : text);

  return (
    <div data-testid="run-round-decision-card">
      <Card className="border-accent/30">
        <CardHeader className="pb-3">
          <CardTitle className="flex items-center gap-2 text-sm">
            <Gavel className="h-4 w-4 text-accent" />
            <span className="text-accent">{gateLabel} Limit Reached</span>
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          <p className="text-xs text-foreground-muted">
            {gateLabel} has used {rounds === undefined ? "all its rounds" : `its ${rounds} ${rounds === 1 ? "round" : "rounds"}`}.
            The builder has worked on its last findings below; they haven&apos;t been checked. The run waits for your decision.
          </p>
          {(run.round_decision?.finding_attempt_ids ?? []).length > 0 && (
            <details className="rounded-md border border-border bg-background/60 px-3 text-sm">
              <summary className="min-h-9 cursor-pointer py-2 text-xs font-medium text-foreground-muted">
                Last Findings
              </summary>
              <div className="max-h-80 overflow-y-auto">
                {run.round_decision!.finding_attempt_ids.map((attemptId) => (
                  <RoundFinding key={attemptId} runId={run.run_id} attemptId={attemptId} />
                ))}
              </div>
            </details>
          )}
          {decision.error && (
            <div role="alert" className={`rounded-md border px-3 py-2 text-sm ${runStatusBannerClass("failed")}`}>
              {decision.error.message}
            </div>
          )}
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              size="sm"
              disabled={pending !== null || (retrying !== null && retrying !== "continue")}
              onClick={() => void decide("continue")}
            >
              <CheckCircle2 className="h-3.5 w-3.5" />
              {pending === "continue" ? "Continuing..." : label("continue", `Continue Without ${gateLabel}`)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={pending !== null || (retrying !== null && retrying !== "one_more_round")}
              onClick={() => void decide("one_more_round")}
            >
              <RotateCw className="h-3.5 w-3.5" />
              {pending === "one_more_round" ? "Starting Round..." : label("one_more_round", "One More Round")}
            </Button>
            <Button type="button" size="sm" variant="ghost" disabled={pending !== null} onClick={onStopRun}>
              <XCircle className="h-3.5 w-3.5" />
              Stop Run
            </Button>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}

function RoundFinding({ runId, attemptId }: { runId: string; attemptId: string }) {
  const detail = useRunExecution(runId, attemptId);
  if (detail.isLoading) {
    return <p className="py-3 text-xs text-foreground-muted">Loading findings…</p>;
  }
  if (detail.isError) {
    return (
      <p role="alert" className="py-3 text-xs text-status-failed">
        These findings could not be loaded.{" "}
        <button type="button" className="min-h-9 underline" onClick={() => void detail.refetch()}>
          Retry Findings
        </button>
      </p>
    );
  }
  return <RunFinalResponse detail={detail.data} />;
}
