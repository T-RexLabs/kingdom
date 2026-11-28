package commandsandbox

import (
	"net"
	"testing"
)

func TestWindowsBrokerListenerUsesAuthorizedPort(t *testing.T) {
	listener, err := ListenLoopbackTCP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().(*net.TCPAddr)
	if !address.IP.Equal(net.IPv4(127, 0, 0, 1)) || address.Port < 49152 || address.Port > 65535 {
		t.Fatalf("broker address %s is outside the authorized Windows firewall range", address)
	}
}
