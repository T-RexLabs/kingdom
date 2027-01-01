package processguardian

import (
	"net"
	"os"
	"testing"

	"kingdom/internal/commandsandbox"

	"golang.org/x/sys/windows"
)

func TestWindowsGuardianBrokerReservationKeepsEndpointBound(t *testing.T) {
	listener, err := commandsandbox.ListenLoopbackTCP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().String()
	file, err := listener.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sandbox := &SandboxSpec{ProxyURL: "http://" + address, BrokerReservation: file}
	protocol, err := brokerReservationForGuardian(os.Getpid(), sandbox)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windowsGuardianBrokerReservation(wireSpec{Command: Command{Sandbox: sandbox}, BrokerReservation: protocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if handle != 0 {
			_ = windows.Closesocket(handle)
		}
	})
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if competing, err := net.Listen("tcp4", address); err == nil {
		_ = competing.Close()
		t.Fatal("broker address was released while the guardian owned a reservation")
	}
	if err := windows.Closesocket(handle); err != nil {
		t.Fatal(err)
	}
	handle = 0
	rebound, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("broker address remained reserved: %v", err)
	}
	_ = rebound.Close()
}

func TestWindowsRefusesLoopbackPortsAndChromium(t *testing.T) {
	for name, sandbox := range map[string]*SandboxSpec{
		"loopback ports": {LoopbackPorts: []LoopbackPort{{Port: 41001}}},
		"host ports":     {HostPorts: []int{3000}},
		"chromium":       {Chromium: true},
	} {
		if err := attachGuardianReservation(nil, sandbox); err == nil {
			t.Fatalf("Windows accepted a sandbox with %s", name)
		}
	}
}
