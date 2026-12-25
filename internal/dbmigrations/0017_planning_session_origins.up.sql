-- A planning session started from a run's Open Item. The item's text is kept
-- as the person saw it, because a run's Open Items are derived from its
-- answers; the run's Work Order never changes, so it is read through the run.
CREATE TABLE planning_session_origins (
  planning_session_id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  open_item_text TEXT NOT NULL CHECK (length(open_item_text) > 0),
  FOREIGN KEY (planning_session_id) REFERENCES planning_sessions(planning_session_id) ON DELETE CASCADE,
  FOREIGN KEY (run_id) REFERENCES workflow_runs(run_id)
);

CREATE INDEX idx_planning_session_origins_run ON planning_session_origins (run_id);
