//go:build !darwin && !linux && !windows

package commandsandbox

import (
	"fmt"
	"net"
	"os"
)

func duplicateTCPListener(*net.TCPListener) (*os.File, error) {
	return nil, fmt.Errorf("TCP listener reservations are unsupported on this platform")
}
