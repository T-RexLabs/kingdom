package state

import (
	"context"
	"database/sql"
	"fmt"
)

// NetworkHost is one host and port a run's tool call asked for, and what
// became of it.
type NetworkHost struct {
	AttemptID, CallID  string
	Host               string
	Port               int
	Outcome            string
	Reason, AllowEntry string
	Requests           int
}

// RunNetworkHosts lists the hosts a run's tool calls asked for: within each
// call refused first, then unreachable, then reached, each by host.
func RunNetworkHosts(ctx context.Context, db *sql.DB, runID string) ([]NetworkHost, error) {
	rows, err := db.QueryContext(ctx, `SELECT pi.attempt_id, nh.call_id, nh.host, nh.port, nh.outcome, nh.reason, nh.allow_entry, nh.requests
		FROM network_hosts nh
		JOIN provider_requests pr ON pr.binding_id = nh.binding_id
		JOIN provider_invocations pi ON pi.provider_invocation_id = pr.run_invocation_id
		WHERE pi.run_id = ?
		ORDER BY pi.attempt_id, nh.call_id, CASE nh.outcome WHEN 'refused' THEN 0 WHEN 'unreachable' THEN 1 ELSE 2 END, nh.host, nh.port`, runID)
	if err != nil {
		return nil, fmt.Errorf("list run network hosts: %w", err)
	}
	defer rows.Close()
	hosts := []NetworkHost{}
	for rows.Next() {
		var host NetworkHost
		if err := rows.Scan(&host.AttemptID, &host.CallID, &host.Host, &host.Port, &host.Outcome, &host.Reason, &host.AllowEntry, &host.Requests); err != nil {
			return nil, fmt.Errorf("scan run network host: %w", err)
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}
