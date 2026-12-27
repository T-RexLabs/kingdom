-- OpenCode is the only workflow engine in this schema version. Keeping this
-- constraint also prevents the existing startup recovery paths from adopting
-- work owned by an engine they do not support.
ALTER TABLE workflow_runs ADD COLUMN backend_engine TEXT NOT NULL DEFAULT 'opencode'
  CHECK (backend_engine = 'opencode');

ALTER TABLE planning_sessions ADD COLUMN backend_engine TEXT NOT NULL DEFAULT 'opencode'
  CHECK (backend_engine IN ('opencode', 'rexy', 'legacy_mixed'));

-- The Rexy pilot bound this exact instance ID before sending a request.
-- Conversations with no Rexy bindings have no Rexy work to recover. If both
-- engines were used before ownership was recorded, do not choose one silently.
WITH legacy_rexy_sessions AS (
  SELECT pi.planning_session_id,
         CASE WHEN EXISTS (
           SELECT 1 FROM planning_provider_invocations other
           LEFT JOIN provider_requests binding
             ON binding.planning_invocation_id = other.planning_provider_invocation_id
           WHERE other.planning_session_id = pi.planning_session_id
             AND (binding.instance_id <> 'rexy-planner'
                  OR (binding.binding_id IS NULL AND other.provider_session_id <> ''))
         ) THEN 'legacy_mixed' ELSE 'rexy' END AS engine
  FROM planning_provider_invocations pi
  JOIN provider_requests request
    ON request.planning_invocation_id = pi.planning_provider_invocation_id
  WHERE request.instance_id = 'rexy-planner'
)
UPDATE planning_sessions
SET backend_engine = legacy.engine
FROM legacy_rexy_sessions legacy
WHERE planning_sessions.planning_session_id = legacy.planning_session_id;

CREATE TRIGGER workflow_run_backend_immutable
BEFORE UPDATE OF backend_engine ON workflow_runs
WHEN NEW.backend_engine IS NOT OLD.backend_engine
BEGIN SELECT RAISE(ABORT, 'workflow run backend is immutable'); END;
CREATE TRIGGER planning_session_backend_immutable
BEFORE UPDATE OF backend_engine ON planning_sessions
WHEN NEW.backend_engine IS NOT OLD.backend_engine
BEGIN SELECT RAISE(ABORT, 'planning session backend is immutable'); END;
