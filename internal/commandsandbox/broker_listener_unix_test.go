//go:build darwin || linux

package commandsandbox

import (
	"errors"
	"net"
	"testing"

	"golang.org/x/sys/unix"

	"kingdom/internal/netaccess"
)

func TestBrokerDuplicateReservationReservesPortAfterClose(t *testing.T) {
	broker, proxy := startTestBroker(t, t.Context(), Options{Policy: limitedTo(t, approvedHost), dialer: netaccess.Dialer{Lookup: publicLookup}})
	reservation, portHold, err := broker.DuplicateReservation()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reservation.Close() })
	if portHold != nil {
		t.Cleanup(func() { _ = portHold.Close() })
	}
	// Export the descriptor the same way os/exec does for ExtraFiles.
	fd := reservation.Fd()
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatalf("exported descriptor lost nonblocking mode: %v", err)
	}
	flags, err = unix.FcntlInt(fd, unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("exported descriptor lost close-on-exec: %v", err)
	}
	connection := openTestProxy(t, "tcp", proxy.Host, "CONNECT", approvedHost+":443", proxy.User.String(), 200)
	connection.Close()
	if err := broker.Close(); err != nil {
		t.Fatal(err)
	}
	if extra, _, err := broker.DuplicateReservation(); !errors.Is(err, net.ErrClosed) {
		if extra != nil {
			_ = extra.Close()
		}
		t.Fatalf("closed broker duplicated a listener: %v", err)
	}
	if replacement, err := net.Listen("tcp4", proxy.Host); !errors.Is(err, unix.EADDRINUSE) {
		if replacement != nil {
			_ = replacement.Close()
		}
		t.Fatalf("reserved proxy address can be rebound or failed unexpectedly: %v", err)
	}
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.Listen("tcp4", proxy.Host)
	if err != nil {
		t.Fatalf("closed reservation still owns proxy address: %v", err)
	}
	_ = replacement.Close()
}
