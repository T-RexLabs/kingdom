-- A network host is one host and port a tool call, such as a command, asked
-- for, and what became of it: reached, refused with Kingdom's reason and the
-- Allowed Hosts entry that would allow it (empty when none can), or
-- unreachable. Each belongs to one tool call of one provider request, so it
-- goes with that request.
CREATE TABLE network_hosts (
  binding_id TEXT NOT NULL REFERENCES provider_requests(binding_id) ON DELETE CASCADE,
  message_id TEXT NOT NULL CHECK (TRIM(message_id) <> ''),
  call_id TEXT NOT NULL CHECK (TRIM(call_id) <> ''),
  host TEXT NOT NULL CHECK (TRIM(host) <> ''),
  port INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
  outcome TEXT NOT NULL CHECK (outcome IN ('reached', 'refused', 'unreachable')),
  reason TEXT NOT NULL,
  allow_entry TEXT NOT NULL,
  requests INTEGER NOT NULL CHECK (requests > 0),
  CHECK ((outcome = 'reached') = (reason = '')),
  CHECK (outcome = 'refused' OR allow_entry = ''),
  PRIMARY KEY (binding_id, message_id, call_id, host, port, outcome)
) WITHOUT ROWID;

CREATE TRIGGER network_host_immutable BEFORE UPDATE ON network_hosts
BEGIN SELECT RAISE(ABORT, 'network host is immutable'); END;
