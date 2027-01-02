package state

import (
	"context"
	"database/sql"
	"fmt"
)

// NetworkHost is one host and port a tool call asked for, and what became
// of it. AttemptID is empty for a planner's call.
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
	return scanNetworkHosts(rows)
}

// PlanningNetworkHosts lists the hosts a planning session's planner's page
// calls asked for, in its own browser and on the runs' pages it opened, by
// call, refused first.
func PlanningNetworkHosts(ctx context.Context, db *sql.DB, planningSessionID string) ([]NetworkHost, error) {
	rows, err := db.QueryContext(ctx, `SELECT '', nh.call_id, nh.host, nh.port, nh.outcome, nh.reason, nh.allow_entry, nh.requests
		FROM network_hosts nh
		JOIN provider_requests pr ON pr.binding_id = nh.binding_id
		JOIN planning_provider_invocations ppi ON ppi.planning_provider_invocation_id = pr.planning_invocation_id
		WHERE ppi.planning_session_id = ?
		ORDER BY nh.call_id, CASE nh.outcome WHEN 'refused' THEN 0 WHEN 'unreachable' THEN 1 ELSE 2 END, nh.host, nh.port`, planningSessionID)
	if err != nil {
		return nil, fmt.Errorf("list planning session network hosts: %w", err)
	}
	return scanNetworkHosts(rows)
}

func scanNetworkHosts(rows *sql.Rows) ([]NetworkHost, error) {
	defer rows.Close()
	hosts := []NetworkHost{}
	for rows.Next() {
		var host NetworkHost
		if err := rows.Scan(&host.AttemptID, &host.CallID, &host.Host, &host.Port, &host.Outcome, &host.Reason, &host.AllowEntry, &host.Requests); err != nil {
			return nil, fmt.Errorf("scan network host: %w", err)
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}
