-- What a run does when a review or validation gate has used all its rework
-- rounds: pass the gate without running it again, ask the Operator, or keep
-- going until it approves. It replaces run_until_all_approve, which meant
-- keep going.
ALTER TABLE workflow_runs ADD COLUMN when_rounds_run_out TEXT NOT NULL DEFAULT 'pass_and_continue'
  CHECK (when_rounds_run_out IN ('pass_and_continue', 'stop_and_ask', 'keep_going'));

UPDATE workflow_runs SET when_rounds_run_out = 'keep_going' WHERE run_until_all_approve = 1;

ALTER TABLE workflow_runs DROP COLUMN run_until_all_approve;

-- A round limit is now at least 1. A run still in progress that set 0 for a
-- gate it has gets 1, so that gate runs once instead of passing unseen.
-- Finished runs keep the limit they ran with.
UPDATE workflow_runs SET max_execution_review_cycles = 1
WHERE max_execution_review_cycles = 0
  AND run_status IN ('pending', 'running', 'awaiting_human_confirmation')
  AND EXISTS (SELECT 1 FROM workflow_nodes wn
              WHERE wn.workflow_definition_id = workflow_runs.workflow_definition_id
                AND wn.node_class = 'execution_review');

UPDATE workflow_runs SET max_validation_rework_cycles = 1
WHERE max_validation_rework_cycles = 0
  AND run_status IN ('pending', 'running', 'awaiting_human_confirmation')
  AND EXISTS (SELECT 1 FROM workflow_nodes wn
              WHERE wn.workflow_definition_id = workflow_runs.workflow_definition_id
                AND wn.node_class = 'validation_gates');
