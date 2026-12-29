-- The runs a planning session's planner opened a page of, so the session can
-- show those runs' Live Apps. A row is written with the receipt of the
-- page_open call that opened the run, so it exists exactly when the planner
-- looked at the run.
CREATE TABLE planning_run_views (
  planning_session_id TEXT NOT NULL REFERENCES planning_sessions(planning_session_id) ON DELETE CASCADE,
  run_id TEXT NOT NULL REFERENCES workflow_runs(run_id),
  first_viewed_at TEXT NOT NULL,
  last_viewed_at TEXT NOT NULL,
  PRIMARY KEY (planning_session_id, run_id)
) WITHOUT ROWID;
