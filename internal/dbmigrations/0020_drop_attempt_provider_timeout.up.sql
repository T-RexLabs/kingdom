-- A provider request has no total duration limit: it is stopped only after
-- silence, and each command by its own timeout. The per-attempt budget is gone.
ALTER TABLE attempt_executions DROP COLUMN provider_timeout_ms;
