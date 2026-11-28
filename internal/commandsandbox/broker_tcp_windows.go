package commandsandbox

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"strconv"

	"golang.org/x/sys/windows"
)

const (
	windowsBrokerFirstPort = 49152
	windowsBrokerLastPort  = 65535
)

// ListenLoopbackTCP starts an IPv4 loopback listener for sandbox HTTPS.
func ListenLoopbackTCP(ctx context.Context) (net.Listener, error) {
	// Match the authorized range in InstallSandboxFirewall.ps1 regardless of
	// how the host configures its dynamic TCP ports.
	const count = windowsBrokerLastPort - windowsBrokerFirstPort + 1
	start := rand.IntN(count)
	var config net.ListenConfig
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
