package opencode

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// SessionLedger knows which of the sessions Kingdom recorded it can no longer
// continue, and remembers those OpenCode no longer holds.
type SessionLedger interface {
	RemovableSessions(context.Context) ([]string, error)
	MarkSessionsRemoved(context.Context, []string) error
}

// Sessions become removable when runs end or planning chats are deleted, which
// no request marks, so the sweep also runs on this interval.
const sessionSweepInterval = 5 * time.Minute

// sessionRemovalBatch bounds how many deletions an interrupted sweep repeats.
// The pause between batches spreads a large first cleanup over minutes, so it
// shares the user's OpenCode database with their own work.
const (
	sessionRemovalBatch = 100
	sessionRemovalPause = time.Second
)

// DeleteSession removes a session and its child sessions from OpenCode's
// database. A session OpenCode no longer holds counts as deleted.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	err := c.send(ctx, c.http, http.MethodDelete, sessionPath(sessionID, ""), nil, nil, nil)
	if serviceErr := (*ServiceError)(nil); errors.As(err, &serviceErr) && serviceErr.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}

// sweepSessions deletes the sessions Kingdom can no longer continue while a
// server runs: when it becomes ready and then on each interval. It never
// starts a server itself.
func (s *Service) sweepSessions(ledger SessionLedger) {
	ticker := time.NewTicker(sessionSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.serverReady:
		case <-ticker.C:
		}
		if started := s.running(); started != nil {
			if err := removeSessions(s.ctx, started, ledger); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("OpenCode session cleanup deferred", "error", err)
			}
		}
	}
}

// removeSessions skips the sessions this server still tracks, which it may yet
// continue, and records deletions in batches so an interrupted sweep resumes.
// A session OpenCode refuses to delete stays owed without holding back the
// rest; an unreachable server ends the sweep.
func removeSessions(ctx context.Context, started *serviceStart, ledger SessionLedger) error {
	sessionIDs, err := ledger.RemovableSessions(ctx)
	if err != nil {
		return err
	}
	var refused error
	removed := make([]string, 0, sessionRemovalBatch)
	for _, sessionID := range sessionIDs {
		if started.capture.tracked(sessionID) {
			continue
		}
		if err = started.client.DeleteSession(ctx, sessionID); err != nil {
			if serviceErr := (*ServiceError)(nil); !errors.As(err, &serviceErr) {
				break
			}
			refused, err = err, nil
			continue
		}
		if removed = append(removed, sessionID); len(removed) == sessionRemovalBatch {
			if markErr := ledger.MarkSessionsRemoved(ctx, removed); markErr != nil {
				return markErr
			}
			removed = removed[:0]
			select {
			case <-ctx.Done():
				return errors.Join(refused, ctx.Err())
			case <-time.After(sessionRemovalPause):
			}
		}
	}
	return errors.Join(err, refused, ledger.MarkSessionsRemoved(context.WithoutCancel(ctx), removed))
}

// running returns the server once it is ready, or nil while none runs.
func (s *Service) running() *serviceStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	attempt := s.attempt
	if s.closed || attempt == nil {
		return nil
	}
	select {
	case <-attempt.done:
	default:
		return nil
	}
	if attempt.err != nil || attempt.capture == nil {
		return nil
	}
	select {
	case <-attempt.process.done:
		return nil
	default:
		return attempt
	}
}
