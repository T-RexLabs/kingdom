package commandsandbox

import (
	"context"
	"net"
	"os"
)

// ReserveInboundPort finds a port a sandboxed command may serve on loopback.
// Windows has no socket that owns it: the command listens itself, and another
// program could take the port between this choice and the command's listen.
// Windows support is under construction.
func ReserveInboundPort(ctx context.Context) (int, *os.File, error) {
	listener, err := ListenLoopbackTCP(ctx)
	if err != nil {
		return 0, nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port, nil, nil
}
