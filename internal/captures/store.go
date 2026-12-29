// Package captures keeps the screenshots agents take of the pages their work
// forms: the lossless PNG of each page_screenshot call, as evidence for
// people, written with the call's receipt.
package captures

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// chunkBytes is the largest piece of a capture one row holds.
const chunkBytes = 1 << 20

// MaxBytes bounds one capture. The browser cuts a capture at 12 million
// pixels, whose PNG stays below this even for noise, at 4 bytes a pixel.
const MaxBytes = 64 << 20

// Capture is one stored screenshot.
type Capture struct {
	ID        string
	RunID     string
	AttemptID string
	// MessageID and CallID are the page_screenshot call that took it.
	MessageID string
	CallID    string
	// Address is the page captured, such as http://localhost:51182/about.
	Address string
	// Title is the page's title, empty when it has none.
	Title     string
	Width     int
	Height    int
	SHA256    string
	SizeBytes int
	CreatedAt string
}

// Shot is a screenshot to keep, from an admitted call.
type Shot struct {
	GrantID   string
	RunID     string
	AttemptID string
	MessageID string
	CallID    string
	Address   string
	Title     string
	Width     int
	Height    int
	PNG       []byte
}

// Record keeps a screenshot in tx, the transaction that records its call's
// receipt, so a capture exists exactly when its call completed.
func Record(ctx context.Context, tx *sql.Tx, shot Shot, now time.Time) (Capture, error) {
	if len(shot.PNG) == 0 || len(shot.PNG) > MaxBytes {
		return Capture{}, fmt.Errorf("a screenshot must be 1 byte to %d MiB, not %d bytes", MaxBytes>>20, len(shot.PNG))
	}
	id, err := newCaptureID()
	if err != nil {
		return Capture{}, err
	}
	sum := sha256.Sum256(shot.PNG)
	capture := Capture{
		ID: id, RunID: shot.RunID, AttemptID: shot.AttemptID, MessageID: shot.MessageID, CallID: shot.CallID, Address: shot.Address, Title: shot.Title,
		Width: shot.Width, Height: shot.Height, SHA256: hex.EncodeToString(sum[:]), SizeBytes: len(shot.PNG), CreatedAt: now.UTC().Format(time.RFC3339Nano),
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO captures(capture_id,grant_id,run_id,attempt_id,message_id,call_id,address,title,width,height,sha256,size_bytes,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		capture.ID, shot.GrantID, capture.RunID, capture.AttemptID, capture.MessageID, capture.CallID, capture.Address, capture.Title, capture.Width, capture.Height, capture.SHA256, capture.SizeBytes, capture.CreatedAt); err != nil {
		return Capture{}, fmt.Errorf("record the screenshot: %w", err)
	}
	for index, chunk := range chunks(shot.PNG) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO capture_chunks(capture_id,chunk_index,content) VALUES(?,?,?)`, capture.ID, index, chunk); err != nil {
			return Capture{}, fmt.Errorf("record the screenshot: %w", err)
		}
	}
	return capture, nil
}

// chunks splits data into pieces of at most chunkBytes.
func chunks(data []byte) [][]byte {
	var pieces [][]byte
	for len(data) > chunkBytes {
		pieces = append(pieces, data[:chunkBytes])
		data = data[chunkBytes:]
	}
	return append(pieces, data)
}

// Store reads kept screenshots.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

const captureColumns = `capture_id,run_id,attempt_id,message_id,call_id,address,title,width,height,sha256,size_bytes,created_at`

func scan(row interface{ Scan(...any) error }) (Capture, error) {
	var c Capture
	err := row.Scan(&c.ID, &c.RunID, &c.AttemptID, &c.MessageID, &c.CallID, &c.Address, &c.Title, &c.Width, &c.Height, &c.SHA256, &c.SizeBytes, &c.CreatedAt)
	return c, err
}

// ForRun returns a run's screenshots, oldest first.
func (s *Store) ForRun(ctx context.Context, runID string) ([]Capture, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+captureColumns+` FROM captures WHERE run_id=? ORDER BY created_at,capture_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	captures := []Capture{}
	for rows.Next() {
		capture, err := scan(rows)
		if err != nil {
			return nil, err
		}
		captures = append(captures, capture)
	}
	return captures, rows.Err()
}

// ErrNotFound means the run has no capture with that ID.
var ErrNotFound = errors.New("the run has no such screenshot")

// Image returns a run's screenshot and its PNG, checked against its digest.
func (s *Store) Image(ctx context.Context, runID, captureID string) (Capture, []byte, error) {
	capture, err := scan(s.db.QueryRowContext(ctx, `SELECT `+captureColumns+` FROM captures WHERE run_id=? AND capture_id=?`, runID, captureID))
	if errors.Is(err, sql.ErrNoRows) {
		return Capture{}, nil, ErrNotFound
	}
	if err != nil {
		return Capture{}, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT content FROM capture_chunks WHERE capture_id=? ORDER BY chunk_index`, captureID)
	if err != nil {
		return Capture{}, nil, err
	}
	defer rows.Close()
	var image bytes.Buffer
	image.Grow(capture.SizeBytes)
	for rows.Next() {
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			return Capture{}, nil, err
		}
		image.Write(chunk)
	}
	if err := rows.Err(); err != nil {
		return Capture{}, nil, err
	}
	sum := sha256.Sum256(image.Bytes())
	if image.Len() != capture.SizeBytes || hex.EncodeToString(sum[:]) != capture.SHA256 {
		return Capture{}, nil, fmt.Errorf("the screenshot %s does not match its digest", captureID)
	}
	return capture, image.Bytes(), nil
}

func newCaptureID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate capture id: %w", err)
	}
	return "cap_" + hex.EncodeToString(raw[:]), nil
}
