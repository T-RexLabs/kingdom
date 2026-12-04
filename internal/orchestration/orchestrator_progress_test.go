package orchestration

import (
	"context"
	"testing"
	"time"
)

// The timer may be saving the last text when the step ends. Closing must wait
// for it, so that progress is stored before the step settles and its error is
// not lost.
func TestProgressWriterCloseWaitsForFlushInProgress(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	job := h.persistHandoffJob(t, h.addInvocation(t, 1), 1)
	mustExec(t, h.db, `CREATE TRIGGER reject_stream_progress_events BEFORE INSERT ON events WHEN NEW.reason_code = 'stream_event' BEGIN SELECT RAISE(FAIL, 'stream progress persistence unavailable'); END`)
	writer := h.loop.newBufferedExecutionProgressWriter(context.Background(), job)

	h.loop.eventSeqMu.Lock() // holds every save back
	writer.mu.Lock()
	writer.buffer.WriteString("last words")
	writer.mu.Unlock()
	go func() { _ = writer.Flush() }()
	for taken := false; !taken; time.Sleep(time.Millisecond) {
		writer.mu.Lock()
		taken = writer.buffer.Len() == 0
		writer.mu.Unlock()
	}

	closed := make(chan error, 1)
	go func() { closed <- writer.Close() }()
	select {
	case err := <-closed:
		h.loop.eventSeqMu.Unlock()
		t.Fatalf("closed while a flush was still running: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	h.loop.eventSeqMu.Unlock()
	if err := <-closed; err == nil {
		t.Fatal("the error of the running flush was lost")
	}
}
