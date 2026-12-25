-- A mixed run still uses OpenCode except for fresh architecture consultations.
-- Empty marks existing runs and runs created without the explicit opt-in.
ALTER TABLE workflow_runs ADD COLUMN rexy_advisor_model TEXT NOT NULL DEFAULT '';

CREATE TRIGGER workflow_run_rexy_advisor_immutable
BEFORE UPDATE OF rexy_advisor_model ON workflow_runs
WHEN NEW.rexy_advisor_model IS NOT OLD.rexy_advisor_model
BEGIN SELECT RAISE(ABORT, 'workflow run advisor model is immutable'); END;
