ALTER TABLE workflow_runs ADD COLUMN rexy_all_bundled_consultations INTEGER NOT NULL DEFAULT 0
    CHECK (rexy_all_bundled_consultations IN (0, 1) AND (rexy_all_bundled_consultations = 0 OR rexy_advisor_model <> ''));

CREATE TRIGGER workflow_runs_rexy_consultation_scope_immutable
BEFORE UPDATE OF rexy_all_bundled_consultations ON workflow_runs
WHEN OLD.rexy_all_bundled_consultations <> NEW.rexy_all_bundled_consultations
BEGIN
    SELECT RAISE(ABORT, 'Rexy consultation scope is immutable');
END;
