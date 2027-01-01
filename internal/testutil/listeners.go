package testutil

import (
	"net"
	"testing"
	"time"
)

// RequireNotListening fails t if any of listeners still accepts connections.
func RequireNotListening(t testing.TB, listeners ...net.Listener) {
	t.Helper()
	for _, listener := range listeners {
		if conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second); err == nil {
			_ = conn.Close()
			t.Fatalf("%s still accepts connections", listener.Addr())
		}
	}
}
