package state

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"

	"kingdom/internal/testutil/testdb"
)

// Intercept the first mailbox mutation after SendMessage has read inside its
// transaction, so a separate real connection can start a write right then.
type mailboxWALConnector struct {
	dsn         string
	base        driver.Driver
	beforeWrite func()
	insertIDs   []string
}

func (c *mailboxWALConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := c.base.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &mailboxWALConn{Conn: conn, connector: c}, nil
}

func (c *mailboxWALConnector) Driver() driver.Driver { return c.base }

type mailboxWALConn struct {
	driver.Conn
	connector *mailboxWALConnector
}

func (c *mailboxWALConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	insert := strings.HasPrefix(query, "INSERT INTO mailbox_messages")
	if insert {
		c.connector.insertIDs = append(c.connector.insertIDs, args[0].Value.(string))
	}
	if insert || strings.HasPrefix(query, "DELETE FROM mailbox_messages") {
		if before := c.connector.beforeWrite; before != nil {
			c.connector.beforeWrite = nil
			before()
		}
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

// A mailbox send holds the write lock from its start: a writer that starts
// inside it waits, then commits on top of the send's result.
func TestMailboxSendSerializesConcurrentWriter(t *testing.T) {
	for _, scenario := range []string{"generated_id", "same_message", "replacement_read_marker"} {
		t.Run(scenario, func(t *testing.T) {
			dsn := testdb.RuntimeDSN(t)
			otherDB, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { otherDB.Close() })
			seedDelegationPolicyFixture(t, otherDB)
			connector := &mailboxWALConnector{dsn: dsn, base: &sqlite.Driver{}}
			db := sql.OpenDB(connector)
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { db.Close() })
			schemas := loadStateTestSchemas(t)
			store, other := NewMailboxStore(db, schemas), NewMailboxStore(otherDB, schemas)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req := SendMailboxMessageRequest{
				MessageID: "msg_contended", RunID: "run_1", FromAgentID: "agent_council", ToAgentID: "agent_coordinator",
				ThreadID: "thread_wal", MessageType: MailboxMessageTypeStatus, Priority: MailboxPriorityNormal,
				PayloadJSON: `{"status":"prepared"}`, CreatedAt: "2026-03-01T16:01:00Z",
			}
			if scenario == "generated_id" {
				req.MessageID = ""
			}
			if scenario == "replacement_read_marker" {
				initial := req
				initial.PayloadJSON, initial.CreatedAt = `{"status":"preparing"}`, "2026-03-01T16:00:00Z"
				if _, err := other.SendMessage(ctx, initial); err != nil {
					t.Fatal(err)
				}
			}
			writer := make(chan error, 1)
			var concurrentMessage MailboxMessage
			connector.beforeWrite = func() {
				go func() {
					if scenario == "replacement_read_marker" {
						writer <- other.MarkRead(ctx, MarkMailboxMessageReadRequest{RunID: req.RunID, MessageID: req.MessageID, ReadAt: "2026-03-01T16:02:00Z"})
						return
					}
					concurrent := req
					concurrent.CreatedAt = "2026-03-01T16:00:30Z"
					if scenario == "generated_id" {
						concurrent.MessageID = "msg_independent"
					}
					var err error
					concurrentMessage, err = other.SendMessage(ctx, concurrent)
					writer <- err
				}()
				select {
				case err := <-writer:
					t.Errorf("concurrent writer finished inside the open send: %v", err)
				case <-time.After(100 * time.Millisecond):
				}
			}
			message, err := store.SendMessage(ctx, req)
			if err != nil {
				t.Fatalf("mailbox send with a concurrent writer: %v", err)
			}
			select {
			case err := <-writer:
				if err != nil {
					t.Fatalf("concurrent writer after the send: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("concurrent writer did not finish after the send")
			}
			if scenario == "generated_id" {
				if message.MessageID == "" || len(connector.insertIDs) != 1 || connector.insertIDs[0] != message.MessageID {
					t.Fatalf("generated message identity: message=%q inserts=%v", message.MessageID, connector.insertIDs)
				}
			}
			if scenario == "same_message" && (message.CreatedAt != "2026-03-01T16:01:00Z" || concurrentMessage != message) {
				t.Fatalf("a later send of the same message must return the committed one: first=%+v later=%+v", message, concurrentMessage)
			}
			if scenario == "replacement_read_marker" {
				message.ReadAt = sql.NullString{String: "2026-03-01T16:02:00Z", Valid: true}
			}
			req.MessageID = message.MessageID
			if replay, err := store.SendMessage(ctx, req); err != nil || replay != message {
				t.Fatalf("idempotent replay changed message: replay=%+v want=%+v err=%v", replay, message, err)
			}
			var messages, revisions, participants int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mailbox_messages`).Scan(&messages); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE event_type = 'mailbox.message_recorded' AND json_extract(payload_json, '$.message_id') = ?`, message.MessageID).Scan(&revisions); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_participants WHERE run_id = 'run_1'`).Scan(&participants); err != nil {
				t.Fatal(err)
			}
			wantMessages, wantRevisions := 1, 1
			if scenario == "generated_id" {
				wantMessages = 2
			}
			if scenario == "replacement_read_marker" {
				wantRevisions = 2
			}
			if messages != wantMessages || revisions != wantRevisions || participants != 2 {
				t.Fatalf("durable effects: messages=%d revisions=%d participants=%d", messages, revisions, participants)
			}
		})
	}
}
