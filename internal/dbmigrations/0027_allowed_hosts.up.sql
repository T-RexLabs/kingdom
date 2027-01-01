-- Allowed Hosts are the hosts every run and planner chat may reach beyond
-- what its Internet Access allows: apps on this machine, hosts on its local
-- network and, under Limited access, public hosts. Each host is netaccess's
-- canonical entry, such as docs.example.com, wiki.internal or localhost:3000.
CREATE TABLE allowed_hosts (
  host TEXT PRIMARY KEY CHECK (TRIM(host) = host AND host <> '' AND host = lower(host) AND length(host) <= 300),
  created_at TEXT NOT NULL
);
