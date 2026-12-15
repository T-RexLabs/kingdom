-- Kingdom continues a step that its own stop interrupted. Startup records why an
-- invocation needs terminal recovery: its process stopped, or its live worker
-- could not save the provider's answer. Markers from before this migration were
-- all set by a live worker.
ALTER TABLE provider_invocations ADD COLUMN terminal_recovery_reason TEXT NOT NULL DEFAULT ''
  CHECK (terminal_recovery_reason IN ('', 'handoff_failed', 'runtime_stopped'));
UPDATE provider_invocations SET terminal_recovery_reason = 'handoff_failed' WHERE terminal_recovery_required_at IS NOT NULL;

-- A restart recovery either resumes the step from its pinned checkpoint or
-- starts it again. Every resume, by an operator or by Kingdom, pins exactly one
-- checkpoint; nothing else pins one.
ALTER TABLE node_attempt_recoveries RENAME TO node_attempt_recoveries_previous;
CREATE TABLE node_attempt_recoveries (
  target_node_run_id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  source_attempt_id TEXT NOT NULL,
  source_node_run_id TEXT NOT NULL,
  trigger TEXT NOT NULL CHECK (trigger IN ('operator_retry', 'operator_rerun', 'operator_resume', 'restart_resume', 'restart_rerun')),
  reason_code TEXT NOT NULL,
  scheduled_at TEXT NOT NULL,
  checkpoint_source_attempt_id TEXT REFERENCES attempt_resume_checkpoints(source_attempt_id),
  CHECK ((trigger IN ('operator_resume', 'restart_resume') AND checkpoint_source_attempt_id IS NOT NULL AND checkpoint_source_attempt_id = source_attempt_id)
    OR (trigger NOT IN ('operator_resume', 'restart_resume') AND checkpoint_source_attempt_id IS NULL)),
  FOREIGN KEY (target_node_run_id, run_id) REFERENCES node_runs(node_run_id, run_id),
  FOREIGN KEY (source_attempt_id, run_id, source_node_run_id) REFERENCES attempt_executions(attempt_id, run_id, node_run_id)
);
INSERT INTO node_attempt_recoveries(target_node_run_id,run_id,node_id,source_attempt_id,source_node_run_id,trigger,reason_code,scheduled_at,checkpoint_source_attempt_id)
SELECT target_node_run_id,run_id,node_id,source_attempt_id,source_node_run_id,trigger,reason_code,scheduled_at,checkpoint_source_attempt_id FROM node_attempt_recoveries_previous;
DROP TABLE node_attempt_recoveries_previous;
CREATE INDEX idx_node_attempt_recoveries_checkpoint
ON node_attempt_recoveries(checkpoint_source_attempt_id) WHERE checkpoint_source_attempt_id IS NOT NULL;
CREATE INDEX idx_node_attempt_recoveries_run_node_scheduled
ON node_attempt_recoveries(run_id,node_id,scheduled_at DESC,target_node_run_id DESC);
CREATE TRIGGER node_attempt_recoveries_immutable BEFORE UPDATE ON node_attempt_recoveries
BEGIN SELECT RAISE(ABORT, 'node attempt recovery provenance is immutable'); END;
