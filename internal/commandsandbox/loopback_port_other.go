//go:build !darwin

package commandsandbox

import (
	"context"
	"fmt"
	"net"
	"os"
)

// ReserveLoopbackPort needs no port hold here: Linux relays exactly
// 127.0.0.1:P into a command's network namespace, and Windows authorizes the
// exact loopback endpoint.
func ReserveLoopbackPort(ctx context.Context) (net.Listener, *os.File, error) {
	listener, err := ListenLoopbackTCP(ctx)
	return listener, nil, err
}

func duplicatePortHold(*os.File) (*os.File, error) {
	return nil, fmt.Errorf("loopback port holds are only used on macOS")
}
