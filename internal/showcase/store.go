// Package showcase keeps the self-contained pages agents publish for people to
// view in Kingdom, and serves them from a listener that holds nothing else.
package showcase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"kingdom/internal/execution/providerrequest"
)

// Version is one published version of a showcase.
type Version struct {
	ShowcaseID string
	Title      string
	Number     int
	SHA256     string
	SizeBytes  int
	// Role and AttemptID name the run step that published the version; a
	// planning session's versions have neither.
	Role      string
	AttemptID string
	// SourceRunID names the planning turn that published a planning session's
	// version, as its reply names it; a run's versions have none.
	SourceRunID string
	// MessageID and CallID are the tool call that published the version, or
	// its source's for a version kept from planning.
	MessageID string
	CallID    string
	CreatedAt string
	// FromPlanning is set on a copy the run's work order kept from the
	// planning session it came from: no step of this run published it.
	FromPlanning bool
}

// Showcase is one titled page of a run, planning session or work order,
// oldest version first.
type Showcase struct {
	ID        string
	Title     string
	CreatedAt string
	Versions  []Version
}

// Store reads published showcases.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Publish stores a showcase_publish call's page as the next version of the
// showcase its title names, in the transaction that admits the call. A replay
// of the call returns the version it published.
func Publish(ctx context.Context, authority *providerrequest.Authority, call providerrequest.ToolCall) (Version, error) {
	var published Version
	err := authority.RunTool(ctx, call, func(ctx context.Context, tx *sql.Tx, run providerrequest.ToolRun) error {
		if run.Replay {
			version, err := versionOfGrant(ctx, tx, run.Grant.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("this showcase call already failed")
			}
			published = version
			return err
		}
		in, err := parseInput(call.Input)
		if err != nil {
			return err
		}
		published, err = insertVersion(ctx, tx, run, call, in)
		return err
	})
	return published, err
}

func insertVersion(ctx context.Context, tx *sql.Tx, run providerrequest.ToolRun, call providerrequest.ToolCall, in input) (Version, error) {
	stamp := run.Now.UTC().Format(time.RFC3339Nano)
	owner, ownerID := "planning_session_id", run.Owner.PlanningSessionID
	var role, attempt sql.NullString
	if run.Owner.Kind == providerrequest.OwnerRun {
		owner, ownerID = "run_id", run.Owner.RunID
		attempt = sql.NullString{String: run.Owner.AttemptID, Valid: true}
		role.Valid = true
		if err := tx.QueryRowContext(ctx, `SELECT required_role FROM node_runs WHERE node_run_id=?`, run.Owner.NodeRunID).Scan(&role.String); err != nil {
			return Version{}, fmt.Errorf("load the publishing step's role: %w", err)
		}
	}
	id, err := newShowcaseID()
	if err != nil {
		return Version{}, err
	}
	// The owner column is one of two constants, never input.
	if _, err := tx.ExecContext(ctx, `INSERT INTO showcases(showcase_id,`+owner+`,title,created_at) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, id, ownerID, in.Title, stamp); err != nil {
		return Version{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT showcase_id FROM showcases WHERE `+owner+`=? AND title=?`, ownerID, in.Title).Scan(&id); err != nil {
		return Version{}, err
	}
	sum := sha256.Sum256([]byte(in.HTML))
	_, err = tx.ExecContext(ctx, `INSERT INTO showcase_versions(showcase_id,version,grant_id,role_id,attempt_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES(?,(SELECT COALESCE(MAX(version),0)+1 FROM showcase_versions WHERE showcase_id=?),?,?,?,?,?,?,?,?,?)`,
		id, id, run.Grant.ID, role, attempt, call.MessageID, call.CallID, hex.EncodeToString(sum[:]), len(in.HTML), stamp, in.HTML)
	if err != nil {
		return Version{}, err
	}
	return versionOfGrant(ctx, tx, run.Grant.ID)
}

const (
	versionColumns = `v.showcase_id,s.title,v.version,v.sha256,v.size_bytes,COALESCE(v.role_id,''),COALESCE(v.attempt_id,''),COALESCE(po.acp_run_id,''),v.message_id,v.call_id,v.created_at,v.grant_id IS NULL`
	// A planning version's turn is the operation whose request made the call;
	// a kept copy has no call of its own.
	versionsJoined = ` FROM showcase_versions v JOIN showcases s ON s.showcase_id=v.showcase_id
LEFT JOIN provider_tool_grants g ON g.grant_id=v.grant_id
LEFT JOIN provider_requests pr ON pr.binding_id=g.binding_id
LEFT JOIN planning_provider_invocations ppi ON ppi.planning_provider_invocation_id=pr.planning_invocation_id
LEFT JOIN planning_operations po ON po.operation_id=ppi.planning_operation_id`
)

func scanVersion(scan func(...any) error) (Version, error) {
	var v Version
	err := scan(&v.ShowcaseID, &v.Title, &v.Number, &v.SHA256, &v.SizeBytes, &v.Role, &v.AttemptID, &v.SourceRunID, &v.MessageID, &v.CallID, &v.CreatedAt, &v.FromPlanning)
	return v, err
}

func versionOfGrant(ctx context.Context, tx *sql.Tx, grantID string) (Version, error) {
	return scanVersion(tx.QueryRowContext(ctx, `SELECT `+versionColumns+versionsJoined+` WHERE v.grant_id=?`, grantID).Scan)
}

// ForRun returns a run's showcases, oldest first.
func (s *Store) ForRun(ctx context.Context, runID string) ([]Showcase, error) {
	return s.list(ctx, "run_id", runID)
}

// ForPlanningSession returns a planning session's showcases, oldest first.
func (s *Store) ForPlanningSession(ctx context.Context, sessionID string) ([]Showcase, error) {
	return s.list(ctx, "planning_session_id", sessionID)
}

func (s *Store) list(ctx context.Context, owner, ownerID string) ([]Showcase, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+versionColumns+`,s.created_at`+versionsJoined+` WHERE s.`+owner+`=? ORDER BY s.rowid,v.version`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	showcases := []Showcase{}
	for rows.Next() {
		var created string
		version, err := scanVersion(func(dest ...any) error { return rows.Scan(append(dest, &created)...) })
		if err != nil {
			return nil, err
		}
		if n := len(showcases); n == 0 || showcases[n-1].ID != version.ShowcaseID {
			showcases = append(showcases, Showcase{ID: version.ShowcaseID, Title: version.Title, CreatedAt: created})
		}
		last := &showcases[len(showcases)-1]
		last.Versions = append(last.Versions, version)
	}
	return showcases, rows.Err()
}

// KeepForWorkOrderTx keeps, for a work order issued from a planning session,
// a copy of the newest version of each of the session's showcases, in the
// transaction that creates the work order, so they outlive the session.
func KeepForWorkOrderTx(ctx context.Context, tx *sql.Tx, sessionID, workOrderID, now string) error {
	return copyNewestTx(ctx, tx, "planning_session_id", sessionID, "work_order_id", workOrderID, now)
}

// StartRunTx gives a new run a copy of each showcase its work order kept, as
// the run's own version 1, in the transaction that creates the run.
func StartRunTx(ctx context.Context, tx *sql.Tx, workOrderID, runID, now string) error {
	return copyNewestTx(ctx, tx, "work_order_id", workOrderID, "run_id", runID, now)
}

// copyNewestTx copies the newest version of each showcase one owner holds to
// another owner as version 1, keeping when it was published. The owner
// columns are constants, never input. Each copy holds its own page: pages are
// at most MaxHTMLBytes, and a work order has few runs.
func copyNewestTx(ctx context.Context, tx *sql.Tx, fromOwner, fromID, toOwner, toID, now string) error {
	rows, err := tx.QueryContext(ctx, `SELECT s.title,v.message_id,v.call_id,v.sha256,v.size_bytes,v.created_at,v.html FROM showcases s JOIN showcase_versions v ON v.showcase_id=s.showcase_id
WHERE s.`+fromOwner+`=? AND v.version=(SELECT MAX(version) FROM showcase_versions WHERE showcase_id=s.showcase_id) ORDER BY s.rowid`, fromID)
	if err != nil {
		return err
	}
	type kept struct {
		title, messageID, callID, sha256, created, html string
		size                                            int
	}
	var copies []kept
	for rows.Next() {
		var k kept
		if err := rows.Scan(&k.title, &k.messageID, &k.callID, &k.sha256, &k.size, &k.created, &k.html); err != nil {
			rows.Close()
			return err
		}
		copies = append(copies, k)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, k := range copies {
		id, err := newShowcaseID()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO showcases(showcase_id,`+toOwner+`,title,created_at) VALUES(?,?,?,?)`, id, toID, k.title, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO showcase_versions(showcase_id,version,grant_id,message_id,call_id,sha256,size_bytes,created_at,html) VALUES(?,1,NULL,?,?,?,?,?,?)`, id, k.messageID, k.callID, k.sha256, k.size, k.created, k.html); err != nil {
			return err
		}
	}
	return nil
}

// Content returns the page of the showcase version with the digest, or false
// when there is none.
func (s *Store) Content(ctx context.Context, showcaseID, digest string) (string, bool, error) {
	var html string
	err := s.db.QueryRowContext(ctx, `SELECT html FROM showcase_versions WHERE showcase_id=? AND sha256=? LIMIT 1`, showcaseID, digest).Scan(&html)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return html, err == nil, err
}

func newShowcaseID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate showcase id: %w", err)
	}
	return "shc_" + hex.EncodeToString(raw[:]), nil
}
