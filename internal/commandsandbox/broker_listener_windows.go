package commandsandbox

import (
	"net"
	"os"
)

func duplicateTCPListener(listener *net.TCPListener) (*os.File, error) {
	// On Windows TCPListener.File creates a Winsock duplicate and arranges
	// for File.Close to use closesocket.
	return listener.File()
}
