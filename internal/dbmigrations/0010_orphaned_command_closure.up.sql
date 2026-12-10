-- Kingdom now stops a command whose guardian was lost and closes its guard with
-- its own proof, so a guard is never quarantined and a cancellation never waits
-- for an operator to recover missing guardian evidence. A cancellation that was
-- waiting that way waits for quiescence again, which the closure resumes.
ALTER TABLE provider_process_guards DROP COLUMN quiescence_evidence_lost_at;

CREATE TABLE attempt_cancel_outbox_rebuild (
  cancel_outbox_id TEXT PRIMARY KEY,
  attempt_id TEXT NOT NULL,
  run_id TEXT NOT NULL,
  node_run_id TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '',
  reason_code TEXT NOT NULL DEFAULT '',
  reason_text TEXT NOT NULL DEFAULT '',
  requested_at TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'published')),
  handoff_state TEXT NOT NULL DEFAULT 'cancellation_requested' CHECK (handoff_state IN ('cancellation_requested', 'cancellation_dispatched', 'awaiting_quiescence', 'stop_retry_requested', 'stop_retry_dispatched', 'awaiting_workspace_quiescence', 'workspace_restore_failed', 'released')),
  publish_attempts INTEGER NOT NULL DEFAULT 0 CHECK (publish_attempts >= 0),
  last_error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  published_at TEXT,
  FOREIGN KEY (attempt_id) REFERENCES attempt_executions(attempt_id),
  FOREIGN KEY (run_id) REFERENCES workflow_runs(run_id),
  FOREIGN KEY (node_run_id) REFERENCES node_runs(node_run_id),
  UNIQUE (attempt_id)
);
INSERT INTO attempt_cancel_outbox_rebuild (cancel_outbox_id, attempt_id, run_id, node_run_id, session_id, reason_code, reason_text,
  requested_at, status, handoff_state, publish_attempts, last_error, created_at, updated_at, published_at)
SELECT cancel_outbox_id, attempt_id, run_id, node_run_id, session_id, reason_code, reason_text, requested_at, status,
  CASE WHEN handoff_state IN ('guardian_evidence_lost', 'guardian_evidence_recovery_requested') THEN 'awaiting_quiescence' ELSE handoff_state END,
  publish_attempts, last_error, created_at, updated_at, published_at
FROM attempt_cancel_outbox;
DROP TABLE attempt_cancel_outbox;
ALTER TABLE attempt_cancel_outbox_rebuild RENAME TO attempt_cancel_outbox;
CREATE INDEX idx_attempt_cancel_outbox_status_created
ON attempt_cancel_outbox (status, created_at, cancel_outbox_id);
