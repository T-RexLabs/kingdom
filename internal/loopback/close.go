package loopback

import (
	"errors"
	"net"
)

// Close closes a server's listeners once the server has stopped.
// http.Server's Shutdown and Close close only the listeners Serve has already
// taken up, so a listener whose Serve goroutine hasn't run yet would go on
// accepting connections. A listener Serve closed already is no error.
func Close(listeners ...net.Listener) error {
	var err error
	for _, listener := range listeners {
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}
	return err
}
