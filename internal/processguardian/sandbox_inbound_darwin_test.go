package processguardian

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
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
// port is already taken there, the holds fail. An address that goes away
// loses its hold.
func TestInboundAddressHoldsFollowTheMacsAddresses(t *testing.T) {
	network := seatbeltNonloopbackAddress(t)
	if network == nil {
		t.Skip("this Mac has no network address")
	}
	ip, _ := netip.AddrFromSlice(network)
	address := networkAddress{ip: ip}
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	var mu sync.Mutex
	var current []networkAddress
	list := func() ([]networkAddress, error) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(current), nil
	}
	set := func(addresses ...networkAddress) {
		mu.Lock()
		defer mu.Unlock()
		current = addresses
	}
	holds, err := startInboundAddressHolds(port, list)
	if err != nil {
		t.Fatal(err)
	}
	defer holds.close()
	// The address appears with its port already taken, as by the command.
	taker, err := holdAddressPort(address, port)
	if err != nil {
		t.Fatal(err)
	}
	set(address)
	if taken, err := holds.refresh(); err != nil || taken == nil || *taken != address {
		t.Fatalf("refresh found %v, %v, want %v taken", taken, err, address)
	}
	// Once held, the address refuses everyone else, and a launch that finds
	// it taken is refused.
	_ = taker.Close()
	if taken, err := holds.refresh(); err != nil || taken != nil {
		t.Fatalf("refresh found %v, %v", taken, err)
	}
	if other, err := holdAddressPort(address, port); err == nil {
		_ = other.Close()
		t.Fatal("a held address was bound again")
	}
	if _, err := startInboundAddressHolds(port, list); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("start with a taken address: %v", err)
	}
	// The address goes away: its hold is released.
	set()
	if taken, err := holds.refresh(); err != nil || taken != nil {
		t.Fatalf("refresh found %v, %v", taken, err)
	}
	other, err := holdAddressPort(address, port)
	if err != nil {
		t.Fatalf("the hold of a gone address was kept: %v", err)
	}
	_ = other.Close()
}

// The holds take loopback-interface aliases too, which the network can
// reach, and leave only loopback addresses.
func TestNetworkAddressesLeaveOnlyLoopback(t *testing.T) {
	addresses, err := networkAddresses()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		if address.ip.IsLoopback() || address.index == 0 {
			t.Errorf("listed %v", address)
		}
	}
}

// FSEvents is out of reach, so Node's fsevents module would leave a server's
// file watcher silently dead. A serving command can't see the module and
// its watcher polls; other commands, such as installs, see it.
func TestSeatbeltHidesFSEventsFromServers(t *testing.T) {
	runner := serveTestRunner(t)
	workspace := serveTestDirectory(t)
	module := filepath.Join(workspace, "web", "node_modules", "fsevents")
	if err := os.MkdirAll(module, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	const script = `cat web/node_modules/fsevents/package.json >/dev/null 2>&1 && echo visible || echo hidden`
	if output, _ := runServeTestCommand(t, runner, workspace, &SandboxSpec{}, script); output != "visible\n" {
		t.Fatalf("a command without an inbound port saw fsevents as %q", output)
	}
	port, socket, err := commandsandbox.ReserveInboundPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	if output, _ := runServeTestCommand(t, runner, workspace, &SandboxSpec{InboundPort: &InboundPort{Port: port, Socket: socket}}, script); output != "hidden\n" {
		t.Fatalf("a serving command saw fsevents as %q", output)
	}
}
