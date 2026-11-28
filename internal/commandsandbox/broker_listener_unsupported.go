//go:build !darwin && !linux

package commandsandbox

import (
	"fmt"
	"net"
	"os"
)

func duplicateTCPListener(*net.TCPListener) (*os.File, error) {
	return nil, fmt.Errorf("inheritable TCP listener reservations require macOS or Linux")
}
