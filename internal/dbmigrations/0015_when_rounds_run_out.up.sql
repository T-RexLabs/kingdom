-- What a run does when a review or validation gate has used all its rework
-- rounds: pass the gate without running it again, ask the Operator, or keep
-- going until it approves. It replaces run_until_all_approve, which meant
-- keep going.
ALTER TABLE workflow_runs ADD COLUMN when_rounds_run_out TEXT NOT NULL DEFAULT 'pass_and_continue'
  CHECK (when_rounds_run_out IN ('pass_and_continue', 'stop_and_ask', 'keep_going'));

UPDATE workflow_runs SET when_rounds_run_out = 'keep_going' WHERE run_until_all_approve = 1;

ALTER TABLE workflow_runs DROP COLUMN run_until_all_approve;
