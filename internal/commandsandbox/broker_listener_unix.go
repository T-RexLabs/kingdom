//go:build darwin || linux

package commandsandbox

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func duplicateTCPListener(listener *net.TCPListener) (*os.File, error) {
	raw, err := listener.SyscallConn()
	if err != nil {
		return nil, err
	}
	var duplicate int
	var duplicateErr error
	if err := raw.Control(func(fd uintptr) {
		duplicate, duplicateErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		return nil, err
	}
	if duplicateErr != nil {
		return nil, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", duplicateErr)
	}
	// TCPListener.File would return a File whose Fd method changes the
	// shared socket to blocking when the guardian inherits it.
	return os.NewFile(uintptr(duplicate), "sandbox HTTPS proxy address"), nil
}
