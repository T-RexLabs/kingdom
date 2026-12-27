package processguardian

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"

	"kingdom/internal/commandsandbox"
)

// Seatbelt lets a command bind its inbound port on every address, so the
// guardian holds it everywhere but loopback: the server can listen only on
// 127.0.0.1 and ::1, and binding the Mac's network address fails like the
// wildcard does.
func TestSeatbeltServerCanListenOnlyOnLoopback(t *testing.T) {
	network := seatbeltNonloopbackAddress(t)
	if network == nil {
		t.Skip("this Mac has no network address")
	}
	runner := serveTestRunner(t)
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	at := func(host string) string { return net.JoinHostPort(host, strconv.Itoa(port)) }
	handle, printed := startServeTestServer(t, runner, serveTestDirectory(t), InboundPort{Port: port, Socket: socket},
		at("0.0.0.0"), at("::"), at(network.String()), at("127.0.0.1"), at("::1"))
	defer stopServeTestServer(t, handle)
	want := []string{at("0.0.0.0") + " refused", at("::") + " refused", at(network.String()) + " refused", at("127.0.0.1") + " bound"}
	if !slices.Equal(printed, want) {
		t.Fatalf("listen results %q, want %q", printed, want)
	}
}

// An address that appears while the command runs is held at once; if its
// port is already taken there, something listens beyond loopback.
func TestInboundAddressHoldsFindATakenPort(t *testing.T) {
	network := seatbeltNonloopbackAddress(t)
	if network == nil {
		t.Skip("this Mac has no network address")
	}
	address, _ := netip.AddrFromSlice(network)
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	var current []netip.Addr
	holds, err := startInboundAddressHolds(port, func() ([]netip.Addr, error) { return current, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer holds.close()
	// The address appears with its port already taken, as by the command.
	listener, err := holdAddressPort(address, port)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	current = []netip.Addr{address}
	if taken, err := holds.refresh(); err != nil || taken != address {
		t.Fatalf("refresh found %v, %v, want %v taken", taken, err, address)
	}
	// Once held, the address refuses everyone else.
	_ = listener.Close()
	if taken, err := holds.refresh(); err != nil || taken.IsValid() {
		t.Fatalf("refresh found %v, %v", taken, err)
	}
	if other, err := holdAddressPort(address, port); err == nil {
		_ = other.Close()
		t.Fatal("a held address was bound again")
	}
	// A port taken before launch refuses the launch.
	if _, err := startInboundAddressHolds(port, func() ([]netip.Addr, error) { return current, nil }); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("start with a taken address: %v", err)
	}
}
