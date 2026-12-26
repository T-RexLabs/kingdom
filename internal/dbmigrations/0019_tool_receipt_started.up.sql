-- A grant now covers every tool call that is not a guarded command, including
-- tools Kingdom runs itself, so its receipt says whether the tool started, not
-- whether a native operation did. SQLite renames the column in the table's
-- checks and triggers too.
ALTER TABLE provider_tool_grants RENAME COLUMN native_started TO started;
