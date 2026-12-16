-- Stop and Ask Me: when a review or validation gate has used its rounds, the
-- run waits for the Operator. awaiting_round_decision names the gate class the
-- run is waiting on; the run stays running, like a plan decision.
ALTER TABLE workflow_runs ADD COLUMN awaiting_round_decision TEXT NOT NULL DEFAULT ''
  CHECK (awaiting_round_decision IN ('', 'execution_review', 'validation_gates'));

-- Each answer. continue covers that gate for the rest of the run;
-- one_more_round gives it one more round.
CREATE TABLE run_round_decisions (
  decision_id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  node_class TEXT NOT NULL CHECK (node_class IN ('execution_review', 'validation_gates')),
  decision TEXT NOT NULL CHECK (decision IN ('continue', 'one_more_round')),
  actor_id TEXT NOT NULL,
  created_at TEXT NOT NULL,
  FOREIGN KEY (run_id) REFERENCES workflow_runs(run_id)
);

CREATE INDEX idx_run_round_decisions_run_class ON run_round_decisions (run_id, node_class);
