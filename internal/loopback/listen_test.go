package loopback

import (
	"net"
	"testing"
)

// Both loopback addresses are held on one port, so no other program can
// answer at localhost on it.
func TestListenHoldsBothLoopbackAddresses(t *testing.T) {
	listeners, port, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	if port == 0 || len(listeners) == 0 {
		t.Fatalf("port %d, %d listeners", port, len(listeners))
	}
	for _, listener := range listeners {
		address := listener.Addr().(*net.TCPAddr)
		if !address.IP.IsLoopback() || address.Port != port {
			t.Fatalf("listener on %s, want loopback port %d", address, port)
		}
	}
}
