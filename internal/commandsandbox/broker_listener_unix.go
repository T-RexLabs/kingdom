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
	var duplicate *os.File
	var duplicateErr error
	if err := raw.Control(func(fd uintptr) {
		// TCPListener.File would return a File whose Fd method changes the
		// shared socket to blocking when the guardian inherits it.
		duplicate, duplicateErr = duplicateDescriptor(fd, "sandbox HTTPS proxy address")
	}); err != nil {
		return nil, err
	}
	return duplicate, duplicateErr
}

func duplicateDescriptor(fd uintptr, name string) (*os.File, error) {
	duplicate, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", err)
	}
	return os.NewFile(uintptr(duplicate), name), nil
}
