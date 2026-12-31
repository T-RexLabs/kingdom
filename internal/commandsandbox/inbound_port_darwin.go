package commandsandbox

import (
	"context"
	"net"
	"os"
)

// ReserveInboundPort finds a port a sandboxed command may serve on loopback
// and returns the socket that owns it for the command's life. On macOS this
// is ReserveLoopbackPort's hold on [::]:port, and the command listens on
// 127.0.0.1 or ::1 itself; the process guardian also holds the port on every
// other address.
func ReserveInboundPort(ctx context.Context) (int, *os.File, error) {
	listener, hold, err := ReserveLoopbackPort(ctx)
	if err != nil {
		return 0, nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port, hold, nil
}
