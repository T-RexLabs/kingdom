-- A symbolic link is project content like a file. Its target text is stored as
-- its content, and the entry type tells the two apart.
CREATE TABLE filesystem_snapshot_entries_rebuild (
  snapshot_id TEXT NOT NULL,
  path TEXT NOT NULL,
  entry_type TEXT NOT NULL CHECK (entry_type IN ('file', 'link', 'delete')),
  blob_id TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  mode_bits INTEGER NOT NULL DEFAULT 0 CHECK (mode_bits >= 0),
  mtime_ns INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (snapshot_id, path),
  FOREIGN KEY (snapshot_id) REFERENCES filesystem_snapshots(snapshot_id)
);
INSERT INTO filesystem_snapshot_entries_rebuild (snapshot_id, path, entry_type, blob_id, size_bytes, mode_bits, mtime_ns)
SELECT snapshot_id, path, entry_type, blob_id, size_bytes, mode_bits, mtime_ns FROM filesystem_snapshot_entries;
DROP TABLE filesystem_snapshot_entries;
ALTER TABLE filesystem_snapshot_entries_rebuild RENAME TO filesystem_snapshot_entries;
CREATE INDEX idx_filesystem_snapshot_entries_path
ON filesystem_snapshot_entries (path, snapshot_id);

ALTER TABLE artifacts ADD COLUMN entry_type TEXT NOT NULL DEFAULT 'file' CHECK (entry_type IN ('file', 'link'));

-- For publication, an empty type means that nothing is there, and 'other' is
-- anything Kingdom does not publish, such as a folder in a file's place.
ALTER TABLE run_publication_paths ADD COLUMN entry_type TEXT NOT NULL DEFAULT '' CHECK (entry_type IN ('', 'file', 'link'));
UPDATE run_publication_paths SET entry_type = 'file' WHERE artifact_action = 'write';

ALTER TABLE run_publication_entries ADD COLUMN expected_entry_type TEXT NOT NULL DEFAULT '' CHECK (expected_entry_type IN ('', 'file', 'link'));
ALTER TABLE run_publication_entries ADD COLUMN observed_entry_type TEXT NOT NULL DEFAULT '' CHECK (observed_entry_type IN ('', 'file', 'link', 'other'));
UPDATE run_publication_entries SET
  expected_entry_type = CASE WHEN expected_sha256 <> '' THEN 'file' ELSE '' END,
  observed_entry_type = CASE WHEN observed_sha256 <> '' THEN 'file' WHEN observed_mode_bits IS NOT NULL THEN 'other' ELSE '' END;
