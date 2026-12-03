package commandsandbox

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	windowsBrokerFirstPort = 49152
	windowsBrokerLastPort  = 65535
	// WindowsExclusiveAddressUse prevents reuse of an active broker endpoint.
	WindowsExclusiveAddressUse = ^windows.SO_REUSEADDR
)

// ListenLoopbackTCP starts an IPv4 loopback listener for sandbox HTTPS.
func ListenLoopbackTCP(ctx context.Context) (net.Listener, error) {
	// Match the authorized range in InstallSandboxFirewall.ps1 regardless of
	// how the host configures its dynamic TCP ports.
	const count = windowsBrokerLastPort - windowsBrokerFirstPort + 1
	start := rand.IntN(count)
	config := net.ListenConfig{Control: func(_, _ string, socket syscall.RawConn) error {
		var optionErr error
		if err := socket.Control(func(fd uintptr) {
			optionErr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, WindowsExclusiveAddressUse, 1)
		}); err != nil {
			return err
		}
		return optionErr
	}}
	for offset := range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		port := windowsBrokerFirstPort + (start+offset)%count
		listener, err := config.Listen(ctx, "tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			return listener, nil
		}
		if !errors.Is(err, windows.WSAEADDRINUSE) && !errors.Is(err, windows.WSAEACCES) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("no authorized HTTPS broker port is available in %d–%d", windowsBrokerFirstPort, windowsBrokerLastPort)
}
