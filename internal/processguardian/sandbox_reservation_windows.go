package processguardian

import (
	"encoding/binary"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"

	"kingdom/internal/commandsandbox"

	"golang.org/x/sys/windows"
)

func attachGuardianReservation(_ *exec.Cmd, sandbox *SandboxSpec) error {
	if sandbox != nil && (len(sandbox.LoopbackPorts) > 0 || len(sandbox.HostPorts) > 0) {
		return fmt.Errorf("sandbox loopback ports are unsupported on Windows")
	}
	if sandbox != nil && sandbox.Chromium {
		return fmt.Errorf("sandboxed Chromium is unsupported on Windows")
	}
	if sandbox != nil && sandbox.InboundPort != nil && sandbox.InboundPort.Socket != nil {
		return fmt.Errorf("a Windows inbound port has no socket: the command listens itself")
	}
	if sandbox == nil || sandbox.ProxyURL == "" {
		return nil
	}
	if sandbox.BrokerReservation == nil {
		return fmt.Errorf("Windows sandbox proxy requires a broker listener reservation")
	}
	file := sandbox.BrokerReservation
	err := validateWindowsBrokerSocket(windows.Handle(file.Fd()), sandbox.ProxyURL)
	runtime.KeepAlive(file)
	return err
}

func brokerReservationForGuardian(pid int, sandbox *SandboxSpec) ([]byte, error) {
	if sandbox == nil || sandbox.BrokerReservation == nil {
		return nil, nil
	}
	file := sandbox.BrokerReservation
	var protocol windows.WSAProtocolInfo
	err := windows.WSADuplicateSocket(windows.Handle(file.Fd()), uint32(pid), &protocol)
	runtime.KeepAlive(file)
	if err != nil {
		return nil, fmt.Errorf("share Windows broker listener with guardian: %w", err)
	}
	return binary.Append(nil, binary.LittleEndian, protocol)
}

func windowsGuardianBrokerReservation(spec wireSpec) (windows.Handle, error) {
	if spec.Command.Sandbox == nil || spec.Command.Sandbox.ProxyURL == "" {
		if len(spec.BrokerReservation) != 0 {
			return 0, fmt.Errorf("unexpected Windows broker listener reservation")
		}
		return 0, nil
	}
	var protocol windows.WSAProtocolInfo
	if len(spec.BrokerReservation) != binary.Size(protocol) {
		return 0, fmt.Errorf("Windows sandbox proxy requires a broker listener reservation")
	}
	if _, err := binary.Decode(spec.BrokerReservation, binary.LittleEndian, &protocol); err != nil {
		return 0, fmt.Errorf("decode Windows broker listener reservation: %w", err)
	}
	// FROM_PROTOCOL_INFO tells Winsock to use the parameters of the original
	// listener. The resulting socket is confined to the guardian process.
	const fromProtocolInfo = -1
	handle, err := windows.WSASocket(fromProtocolInfo, fromProtocolInfo, fromProtocolInfo, &protocol, 0, windows.WSA_FLAG_OVERLAPPED|windows.WSA_FLAG_NO_HANDLE_INHERIT)
	if err != nil {
		return 0, fmt.Errorf("adopt Windows broker listener reservation: %w", err)
	}
	if err := validateWindowsBrokerSocket(handle, spec.Command.Sandbox.ProxyURL); err != nil {
		_ = windows.Closesocket(handle)
		return 0, err
	}
	return handle, nil
}

func validateWindowsBrokerSocket(socket windows.Handle, proxyURL string) error {
	endpoint, err := url.Parse(proxyURL)
	if err != nil {
		return fmt.Errorf("parse Windows broker reservation endpoint: %w", err)
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("invalid Windows broker reservation port")
	}
	addr, err := windows.Getsockname(socket)
	if err != nil {
		return fmt.Errorf("identify Windows broker listener: %w", err)
	}
	bound, ok := addr.(*windows.SockaddrInet4)
	if !ok || bound.Addr != [4]byte{127, 0, 0, 1} || bound.Port != port {
		return fmt.Errorf("Windows broker reservation does not own the exact proxy endpoint")
	}
	const soAcceptConn = 0x0002
	accepting, err := windows.GetsockoptInt(socket, windows.SOL_SOCKET, soAcceptConn)
	if err != nil || accepting == 0 {
		return fmt.Errorf("Windows broker reservation is not a listening socket")
	}
	exclusive, err := windows.GetsockoptInt(socket, windows.SOL_SOCKET, commandsandbox.WindowsExclusiveAddressUse)
	if err != nil || exclusive == 0 {
		return fmt.Errorf("Windows broker listener must exclusively reserve its endpoint")
	}
	return nil
}
