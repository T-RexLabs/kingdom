-- Kingdom deletes each OpenCode session it created once it can no longer
-- continue it. A row records a session whose deletion Kingdom still owes
-- (removed_at NULL) or has made. Deleting a planning chat cascades to its
-- requests, so the trigger first records their sessions as owed.
CREATE TABLE provider_session_removals (
  provider_session_id TEXT PRIMARY KEY CHECK (TRIM(provider_session_id) <> ''),
  removed_at TEXT
);
CREATE TRIGGER provider_requests_session_removal_owed AFTER DELETE ON provider_requests
WHEN NOT EXISTS (SELECT 1 FROM provider_requests WHERE provider_session_id = OLD.provider_session_id)
BEGIN INSERT OR IGNORE INTO provider_session_removals(provider_session_id) VALUES (OLD.provider_session_id); END;
