-- A run's Internet Access decides what its agents reach: off reaches
-- nothing, limited the package registries and the Allowed Hosts, full every
-- public host and the Allowed Hosts.
ALTER TABLE workflow_runs ADD COLUMN internet_access TEXT NOT NULL DEFAULT 'full' CHECK (internet_access IN ('off', 'limited', 'full'));
