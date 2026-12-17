import type { RunDetailSummary } from "@/api/hooks";

type ReworkRun = Pick<
  RunDetailSummary,
  | "reviews"
  | "validations"
  | "when_rounds_run_out"
  | "review_rework_cycles"
  | "validation_rework_waves"
  | "max_execution_review_cycles"
  | "max_validation_rework_cycles"
  | "review_not_rerun"
  | "validation_not_rerun"
>;

export function RunReworkSummary({ run }: { run: ReworkRun }) {
  const keepGoing = run.when_rounds_run_out === "keep_going";
  return (
    <section aria-label="Review and validation rounds" className="text-xs">
      <dl className="flex flex-wrap gap-x-6 gap-y-2">
        <GateRounds
          label="Review Rounds"
          gate="Review"
          enabled={run.reviews !== false}
          rounds={run.review_rework_cycles}
          limit={run.max_execution_review_cycles}
          keepGoing={keepGoing}
          notRerun={run.review_not_rerun}
        />
        <GateRounds
          label="Validation Rounds"
          gate="Validation"
          enabled={run.validations !== false}
          rounds={run.validation_rework_waves}
          limit={run.max_validation_rework_cycles}
          keepGoing={keepGoing}
          notRerun={run.validation_not_rerun}
        />
      </dl>
    </section>
  );
}

function GateRounds({
  label,
  gate,
  enabled,
  rounds,
  limit,
  keepGoing,
  notRerun,
}: {
  label: string;
  gate: string;
  enabled: boolean;
  rounds: number;
  limit?: number;
  keepGoing: boolean;
  notRerun?: ReworkRun["review_not_rerun"];
}) {
  return (
    <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
      <dt className="text-foreground-muted">{label}</dt>
      <dd className="flex flex-wrap items-baseline gap-x-2 gap-y-1 tabular-nums">
        {!enabled ? (
          <span title={`This run has no ${gate.toLowerCase()} step.`}>Off</span>
        ) : (
          <span
            title={
              keepGoing
                ? `${gate} keeps going until it approves.`
                : `${rounds} rework ${rounds === 1 ? "round" : "rounds"} requested; limit ${limit ?? "not recorded"}.`
            }
          >
            {rounds}{" "}
            <span className="text-foreground-muted">
              {keepGoing ? "· No Limit" : limit === undefined ? "· Limit Not Recorded" : `/ ${limit}`}
            </span>
          </span>
        )}
        {notRerun && (
          <span className="text-status-blocked">
            {notRerun === "operator_continued" ? `Continued Without ${gate}` : "Not Rerun After Limit"}
          </span>
        )}
      </dd>
    </div>
  );
}
