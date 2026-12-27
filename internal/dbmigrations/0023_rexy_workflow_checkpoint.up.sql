-- A boundary belongs to one exact request. An accepted but incomplete turn
-- replaces the previous boundary before any new tool can change the tree.
CREATE TABLE rexy_workflow_boundaries (
    binding_id TEXT PRIMARY KEY NOT NULL REFERENCES provider_requests(binding_id) ON DELETE CASCADE,
    turn_index INTEGER NOT NULL CHECK (turn_index BETWEEN 1 AND 32),
    transcript BLOB CHECK (length(transcript) BETWEEN 1 AND 33554432)
);
