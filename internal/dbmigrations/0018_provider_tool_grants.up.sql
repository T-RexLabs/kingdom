-- Kingdom's tool registry is the one list of the tools it admits, so the table
-- no longer names them. Each grant instead records, when it is admitted,
-- whether its tool can change the workspace: only such a grant owes a receipt
-- and makes its attempt unsafe to repeat. Every earlier grant was one of
-- OpenCode's file tools, where only reads and searches change nothing.
CREATE TABLE provider_tool_grants (
  grant_id TEXT PRIMARY KEY CHECK (TRIM(grant_id) <> ''),
  binding_id TEXT NOT NULL REFERENCES provider_requests(binding_id) ON DELETE CASCADE,
  message_id TEXT NOT NULL CHECK (TRIM(message_id) <> ''),
  call_id TEXT NOT NULL CHECK (TRIM(call_id) <> ''),
  tool TEXT NOT NULL CHECK (TRIM(tool) <> ''),
  input_json TEXT NOT NULL CHECK (json_valid(input_json)),
  identity_digest TEXT NOT NULL CHECK (length(identity_digest) = 64 AND identity_digest NOT GLOB '*[^0-9a-f]*'),
  changes_workspace INTEGER NOT NULL CHECK (changes_workspace IN (0,1)),
  outcome TEXT CHECK (outcome IN ('completed','failed','aborted')),
  native_started INTEGER CHECK (native_started IN (0,1)),
  created_at TEXT NOT NULL,
  completed_at TEXT,
  CHECK ((outcome IS NULL AND native_started IS NULL AND completed_at IS NULL) OR
    (outcome IS NOT NULL AND native_started IS NOT NULL AND completed_at IS NOT NULL AND ((outcome IN ('completed','failed') AND native_started = 1) OR (outcome = 'aborted' AND native_started = 0)))),
  UNIQUE (binding_id,message_id,call_id)
);
INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,native_started,created_at,completed_at)
SELECT grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,tool NOT IN ('read','glob','grep'),outcome,native_started,created_at,completed_at
FROM provider_native_grants;
DROP TABLE provider_native_grants;
CREATE TRIGGER provider_tool_grant_identity_immutable BEFORE UPDATE OF grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,created_at ON provider_tool_grants
BEGIN SELECT RAISE(ABORT, 'tool grant identity is immutable'); END;
CREATE TRIGGER provider_tool_grant_receipt_immutable BEFORE UPDATE OF outcome,native_started,completed_at ON provider_tool_grants
WHEN OLD.outcome IS NOT NULL AND (NEW.outcome IS NOT OLD.outcome OR NEW.native_started IS NOT OLD.native_started OR NEW.completed_at IS NOT OLD.completed_at)
BEGIN SELECT RAISE(ABORT, 'tool receipt is immutable'); END;
