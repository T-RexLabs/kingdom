package showcase

import (
	"fmt"
	"net"
	"strconv"
)

// portAttempts bounds how often a port whose IPv6 loopback is taken is given
// up for another.
const portAttempts = 10

// listenLoopback listens on a free port of 127.0.0.1 and on the same port of
// [::1]. Browsers try [::1] first for localhost, so without the second
// listener another program could answer at Kingdom's content address. A host
// without IPv6 has no [::1] to take.
func listenLoopback() ([]net.Listener, int, error) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		v4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, 0, fmt.Errorf("listen for showcases: %w", err)
		}
		return []net.Listener{v4}, v4.Addr().(*net.TCPAddr).Port, nil
	}
	_ = probe.Close()
	var taken error
	for range portAttempts {
		v4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, 0, fmt.Errorf("listen for showcases: %w", err)
		}
		port := v4.Addr().(*net.TCPAddr).Port
		v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
		if err == nil {
			return []net.Listener{v4, v6}, port, nil
		}
		_ = v4.Close()
		taken = err
	}
	return nil, 0, fmt.Errorf("listen for showcases: no port was free on both loopback addresses after %d tries: %w", portAttempts, taken)
}
