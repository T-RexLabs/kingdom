-- A run's browser is the headless browser its agents look at pages with,
-- which Kingdom starts under the process guardian. Its ownership is recorded
-- before the browser is released, and closed only with proof that every
-- browser process stopped, so a Kingdom crash can never leave a running
-- browser unrecorded, nor its folder removed under it.
CREATE TABLE browser_instances (
  instance_id TEXT PRIMARY KEY CHECK (TRIM(instance_id) <> ''),
  run_id TEXT NOT NULL CHECK (TRIM(run_id) <> ''),
  guard_id TEXT NOT NULL UNIQUE CHECK (TRIM(guard_id) <> ''),
  ownership_json TEXT NOT NULL CHECK (json_valid(ownership_json)),
  state_dir TEXT NOT NULL CHECK (TRIM(state_dir) <> ''),
  started_at TEXT NOT NULL,
  quiescent_at TEXT,
  quiescence_basis TEXT CHECK (quiescence_basis IN ('guardian','absence')),
  CHECK ((quiescent_at IS NULL) = (quiescence_basis IS NULL))
);
CREATE INDEX idx_browser_instances_open ON browser_instances(run_id) WHERE quiescent_at IS NULL;
CREATE TRIGGER browser_instance_identity_immutable BEFORE UPDATE OF instance_id,run_id,guard_id,ownership_json,state_dir,started_at ON browser_instances
BEGIN SELECT RAISE(ABORT, 'browser instance identity is immutable'); END;
CREATE TRIGGER browser_instance_closure_immutable BEFORE UPDATE OF quiescent_at,quiescence_basis ON browser_instances
WHEN OLD.quiescent_at IS NOT NULL
BEGIN SELECT RAISE(ABORT, 'browser instance closure cannot change'); END;
