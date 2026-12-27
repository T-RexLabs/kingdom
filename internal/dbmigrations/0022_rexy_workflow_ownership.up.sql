-- The previous CHECK guarantees that replacing the column with the same
-- default preserves every existing run's owner, including mixed pilot runs.
DROP TRIGGER workflow_run_backend_immutable;
ALTER TABLE workflow_runs DROP COLUMN backend_engine;
ALTER TABLE workflow_runs ADD COLUMN backend_engine TEXT NOT NULL DEFAULT 'opencode'
    CHECK (backend_engine IN ('opencode', 'rexy'));

CREATE TRIGGER workflow_run_backend_immutable
BEFORE UPDATE OF backend_engine ON workflow_runs
WHEN NEW.backend_engine IS NOT OLD.backend_engine
BEGIN
    SELECT RAISE(ABORT, 'workflow run backend is immutable');
END;
