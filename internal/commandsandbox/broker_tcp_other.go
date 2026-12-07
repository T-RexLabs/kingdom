//go:build !windows

package commandsandbox

import (
	"context"
	"net"
)

// ListenLoopbackTCP starts an IPv4 loopback listener for sandbox HTTPS.
func ListenLoopbackTCP(ctx context.Context) (net.Listener, error) {
	var config net.ListenConfig
	return config.Listen(ctx, "tcp4", "127.0.0.1:0")
}
