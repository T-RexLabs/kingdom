-- A planner chat has its own Internet Access, as a run has.
ALTER TABLE planning_sessions ADD COLUMN internet_access TEXT NOT NULL DEFAULT 'full' CHECK (internet_access IN ('off', 'limited', 'full'));

-- A browser belongs to a run, or to a planning session whose planner opens
-- web pages of its own.
CREATE TABLE browser_instances_next (
  instance_id TEXT PRIMARY KEY CHECK (TRIM(instance_id) <> ''),
  run_id TEXT CHECK (run_id IS NULL OR TRIM(run_id) <> ''),
  planning_session_id TEXT CHECK (planning_session_id IS NULL OR TRIM(planning_session_id) <> ''),
  guard_id TEXT NOT NULL UNIQUE CHECK (TRIM(guard_id) <> ''),
  ownership_json TEXT NOT NULL CHECK (json_valid(ownership_json)),
  state_dir TEXT NOT NULL CHECK (TRIM(state_dir) <> ''),
  started_at TEXT NOT NULL,
  quiescent_at TEXT,
  quiescence_basis TEXT CHECK (quiescence_basis IN ('guardian','absence')),
  CHECK ((run_id IS NULL) <> (planning_session_id IS NULL)),
  CHECK ((quiescent_at IS NULL) = (quiescence_basis IS NULL))
);
INSERT INTO browser_instances_next(instance_id,run_id,guard_id,ownership_json,state_dir,started_at,quiescent_at,quiescence_basis)
  SELECT instance_id,run_id,guard_id,ownership_json,state_dir,started_at,quiescent_at,quiescence_basis FROM browser_instances;
DROP TABLE browser_instances;
ALTER TABLE browser_instances_next RENAME TO browser_instances;
CREATE INDEX idx_browser_instances_open ON browser_instances(run_id, planning_session_id) WHERE quiescent_at IS NULL;
CREATE TRIGGER browser_instance_identity_immutable BEFORE UPDATE OF instance_id,run_id,planning_session_id,guard_id,ownership_json,state_dir,started_at ON browser_instances
BEGIN SELECT RAISE(ABORT, 'browser instance identity is immutable'); END;
CREATE TRIGGER browser_instance_closure_immutable BEFORE UPDATE OF quiescent_at,quiescence_basis ON browser_instances
WHEN OLD.quiescent_at IS NOT NULL
BEGIN SELECT RAISE(ABORT, 'browser instance closure cannot change'); END;
