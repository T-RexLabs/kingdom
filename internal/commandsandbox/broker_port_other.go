//go:build !darwin

package commandsandbox

import (
	"context"
	"fmt"
	"net"
	"os"
)

// listenBrokerTCP needs no port hold here: Linux reaches the broker through a
// relay into the command's network namespace, and Windows authorizes the
// exact loopback endpoint.
func listenBrokerTCP(ctx context.Context) (net.Listener, *os.File, error) {
	listener, err := ListenLoopbackTCP(ctx)
	return listener, nil, err
}

func duplicatePortHold(*os.File) (*os.File, error) {
	return nil, fmt.Errorf("broker port holds are only used on macOS")
}
