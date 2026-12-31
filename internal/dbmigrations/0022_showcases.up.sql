-- A showcase is a self-contained page an agent publishes for people to view in
-- Kingdom. It belongs to a run, a planning session or a work order and is named
-- by its title there; publishing the same title again adds a version. A
-- published version is the outcome of exactly one admitted tool call, so it
-- goes when its call's grant goes, and a planning session's showcases go with
-- the session. A work order keeps a copy of the newest version of each
-- showcase of the planning session it came from, and each of its runs starts
-- with a copy of those: a copy has no grant and names no step, and keeps the
-- message and call that published its source.
CREATE TABLE showcases (
  showcase_id TEXT PRIMARY KEY CHECK (TRIM(showcase_id) <> ''),
  run_id TEXT REFERENCES workflow_runs(run_id),
  planning_session_id TEXT REFERENCES planning_sessions(planning_session_id) ON DELETE CASCADE,
  work_order_id TEXT REFERENCES work_orders(work_order_id),
  title TEXT NOT NULL CHECK (length(title) > 0),
  created_at TEXT NOT NULL,
  CHECK ((run_id IS NOT NULL) + (planning_session_id IS NOT NULL) + (work_order_id IS NOT NULL) = 1),
  UNIQUE (run_id, title),
  UNIQUE (planning_session_id, title),
  UNIQUE (work_order_id, title)
);

CREATE TABLE showcase_versions (
  showcase_id TEXT NOT NULL REFERENCES showcases(showcase_id) ON DELETE CASCADE,
  version INTEGER NOT NULL CHECK (version >= 1),
  grant_id TEXT UNIQUE REFERENCES provider_tool_grants(grant_id) ON DELETE CASCADE,
  -- The role and attempt are set for a version a run's step published; a
  -- planning session has one agent, and a copy names no step.
  role_id TEXT REFERENCES roles(role_id),
  attempt_id TEXT REFERENCES attempt_executions(attempt_id),
  message_id TEXT NOT NULL CHECK (TRIM(message_id) <> ''),
  call_id TEXT NOT NULL CHECK (TRIM(call_id) <> ''),
  sha256 TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
  size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
  created_at TEXT NOT NULL,
  html TEXT NOT NULL CHECK (length(CAST(html AS BLOB)) = size_bytes),
  PRIMARY KEY (showcase_id, version),
  CHECK ((role_id IS NULL) = (attempt_id IS NULL)),
  CHECK (grant_id IS NOT NULL OR role_id IS NULL)
);

CREATE TRIGGER showcase_identity_immutable BEFORE UPDATE ON showcases
BEGIN SELECT RAISE(ABORT, 'showcase is immutable'); END;
CREATE TRIGGER showcase_version_immutable BEFORE UPDATE ON showcase_versions
BEGIN SELECT RAISE(ABORT, 'showcase version is immutable'); END;
