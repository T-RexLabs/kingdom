package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"kingdom/internal/netaccess"
)

// MaxAllowedHosts bounds the list, which every command and page checks.
const MaxAllowedHosts = 500

// ErrAllowedHostsFull is an add when the list already holds MaxAllowedHosts.
var ErrAllowedHostsFull = errors.New("the allowed hosts list is full")

// AllowedHost is one entry of the Allowed Hosts.
type AllowedHost struct {
	Host      string
	CreatedAt string
}

// ListAllowedHosts returns the Allowed Hosts in alphabetical order.
func ListAllowedHosts(ctx context.Context, db *sql.DB) ([]AllowedHost, error) {
	rows, err := db.QueryContext(ctx, `SELECT host, created_at FROM allowed_hosts ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("list allowed hosts: %w", err)
	}
	defer rows.Close()
	hosts := []AllowedHost{}
	for rows.Next() {
		var host AllowedHost
		if err := rows.Scan(&host.Host, &host.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan allowed host: %w", err)
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

// AllowedHostNames returns the Allowed Hosts' entries in alphabetical order,
// for an agent's prompt.
func AllowedHostNames(ctx context.Context, db *sql.DB) ([]string, error) {
	hosts, err := ListAllowedHosts(ctx, db)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(hosts))
	for i, host := range hosts {
		names[i] = host.Host
	}
	return names, nil
}

// AllowedHostNames returns the Allowed Hosts' entries, for the planner's prompt.
func (s *PlanningStore) AllowedHostNames(ctx context.Context) ([]string, error) {
	return AllowedHostNames(ctx, s.db)
}

// AddAllowedHost adds a canonical entry. Adding one already there keeps it
// as it was and reports added false.
func AddAllowedHost(ctx context.Context, db *sql.DB, host, createdAt string) (AllowedHost, bool, error) {
	if parsed, err := netaccess.ParseHost(host); err != nil || parsed.String() != host {
		return AllowedHost{}, false, fmt.Errorf("allowed host %q is not a canonical entry", host)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return AllowedHost{}, false, fmt.Errorf("begin add allowed host: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	existing := AllowedHost{Host: host}
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM allowed_hosts WHERE host = ?`, host).Scan(&existing.CreatedAt)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return AllowedHost{}, false, fmt.Errorf("read allowed host: %w", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM allowed_hosts`).Scan(&count); err != nil {
		return AllowedHost{}, false, fmt.Errorf("count allowed hosts: %w", err)
	}
	if count >= MaxAllowedHosts {
		return AllowedHost{}, false, ErrAllowedHostsFull
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO allowed_hosts (host, created_at) VALUES (?, ?)`, host, createdAt); err != nil {
		return AllowedHost{}, false, fmt.Errorf("insert allowed host: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AllowedHost{}, false, fmt.Errorf("commit allowed host: %w", err)
	}
	return AllowedHost{Host: host, CreatedAt: createdAt}, true, nil
}

// RemoveAllowedHost removes an entry and reports whether it was there.
func RemoveAllowedHost(ctx context.Context, db *sql.DB, host string) (bool, error) {
	result, err := db.ExecContext(ctx, `DELETE FROM allowed_hosts WHERE host = ?`, host)
	if err != nil {
		return false, fmt.Errorf("remove allowed host: %w", err)
	}
	removed, err := result.RowsAffected()
	return removed > 0, err
}
