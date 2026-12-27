//go:build !darwin && !windows

package commandsandbox

import (
	"context"
	"fmt"
	"net"
	"os"
)

// ReserveInboundPort finds a port a sandboxed command may serve on loopback
// and returns the socket that owns it for the command's life. On Linux this
// is a listener on 127.0.0.1:port, which the process guardian serves by
// relaying each connection to the same port in the command's network
// namespace.
func ReserveInboundPort(ctx context.Context) (int, *os.File, error) {
	listener, err := ListenLoopbackTCP(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer listener.Close()
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		return 0, nil, fmt.Errorf("inbound port listener is not TCP")
	}
	socket, err := tcp.File()
	if err != nil {
		return 0, nil, fmt.Errorf("keep the inbound port listener: %w", err)
	}
	return tcp.Addr().(*net.TCPAddr).Port, socket, nil
}
