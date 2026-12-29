-- A capture is a screenshot an agent or the planner took of a page a run's
-- work forms: the lossless PNG of the very capture the model was shown a
-- smaller copy of, kept as evidence for people. Each is the outcome of
-- exactly one admitted page_screenshot call, written with that call's
-- receipt, so it goes when its call's grant goes.
CREATE TABLE captures (
  capture_id TEXT PRIMARY KEY CHECK (TRIM(capture_id) <> ''),
  grant_id TEXT NOT NULL UNIQUE REFERENCES provider_tool_grants(grant_id) ON DELETE CASCADE,
  -- run_id is the run whose page was captured.
  run_id TEXT NOT NULL REFERENCES workflow_runs(run_id),
  -- Who took it: a run's attempt, or one turn of a planning session.
  attempt_id TEXT REFERENCES attempt_executions(attempt_id),
  planning_session_id TEXT REFERENCES planning_sessions(planning_session_id) ON DELETE CASCADE,
  planning_operation_id TEXT REFERENCES planning_operations(operation_id) ON DELETE CASCADE,
  message_id TEXT NOT NULL CHECK (TRIM(message_id) <> ''),
  call_id TEXT NOT NULL CHECK (TRIM(call_id) <> ''),
  -- address is the page the agent captured, such as http://localhost:51182/about.
  address TEXT NOT NULL CHECK (TRIM(address) <> ''),
  -- title is the page's title when it was captured, empty when it has none.
  title TEXT NOT NULL,
  width INTEGER NOT NULL CHECK (width > 0),
  height INTEGER NOT NULL CHECK (height > 0),
  sha256 TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
  size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
  created_at TEXT NOT NULL,
  CHECK ((attempt_id IS NOT NULL AND planning_session_id IS NULL AND planning_operation_id IS NULL)
      OR (attempt_id IS NULL AND planning_session_id IS NOT NULL AND planning_operation_id IS NOT NULL))
);
CREATE INDEX idx_captures_run ON captures(run_id, created_at, capture_id);
CREATE INDEX idx_captures_planning_session ON captures(planning_session_id, created_at, capture_id) WHERE planning_session_id IS NOT NULL;

CREATE TABLE capture_chunks (
  capture_id TEXT NOT NULL REFERENCES captures(capture_id) ON DELETE CASCADE,
  chunk_index INTEGER NOT NULL CHECK (chunk_index >= 0),
  content BLOB NOT NULL CHECK (length(content) > 0 AND length(content) <= 1048576),
  PRIMARY KEY (capture_id, chunk_index)
) WITHOUT ROWID;

CREATE TRIGGER capture_immutable BEFORE UPDATE ON captures
BEGIN SELECT RAISE(ABORT, 'capture is immutable'); END;
CREATE TRIGGER capture_chunk_immutable BEFORE UPDATE ON capture_chunks
BEGIN SELECT RAISE(ABORT, 'capture chunk is immutable'); END;
