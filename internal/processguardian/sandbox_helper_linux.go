package processguardian

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func dispatchSandboxHelper(args []string) int {
	if len(args) == 2 && args[0] == linuxSandboxRelayProbe {
		if err := checkLinuxSandboxProxy(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "Bubblewrap relay probe:", err)
			return 125
		}
		return 0
	}
	code, err := runLinuxSandboxPayload()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Bubblewrap namespace init:", err)
		return 125
	}
	return code
}

func runLinuxSandboxPayload() (int, error) {
	if os.Getpid() != 1 {
		return 0, fmt.Errorf("sandbox helper did not become PID 1")
	}
	// The admitted shell runs as the same mapped UID. Prevent it from
	// opening namespace init descriptors through /proc or process APIs.
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return 0, fmt.Errorf("protect sandbox supervisor descriptors: %w", err)
	}
	control := os.NewFile(3, "sandbox-release")
	status := os.NewFile(4, "sandbox-status")
	relay := os.NewFile(5, "sandbox-relay")
	stderr := os.NewFile(7, "sandbox-command-stderr")
	defer closeFiles(control, status, relay, stderr)
	for _, fd := range []int{3, 4, 5, 7} {
		unix.CloseOnExec(fd)
	}
	var payload linuxSandboxPayload
	if err := readFrame(control, &payload); err != nil {
		return 0, fmt.Errorf("read sandbox command: %w", err)
	}
	if err := validateLinuxSandboxBinds(payload.Binds); err != nil {
		return 0, err
	}
	extraFiles, err := linuxSandboxExtraFiles(len(payload.Binds), payload.ExtraFiles)
	if err != nil {
		return 0, err
	}
	defer closeFiles(extraFiles...)
	if len(payload.Relays) > 0 || payload.Inbound != 0 {
		stream, err := linuxRelayConn(relay)
		if err != nil {
			return 0, err
		}
		defer stream.Close()
		if payload.Inbound != 0 {
			go deliverLinuxInboundConnections(stream, payload.Inbound)
		}
		for index, port := range payload.Relays {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
			if err != nil {
				return 0, fmt.Errorf("start sandbox loopback relay: %w", err)
			}
			defer listener.Close()
			go sendLinuxRelayConnections(listener, stream, byte(index))
		}
	}
	if _, err := status.Write([]byte{linuxSandboxReady}); err != nil {
		return 0, err
	}
	release, err := readControl(control)
	if err != nil || release != 'R' {
		return 125, nil
	}
	commandStarted := make(chan struct{})
	var cancelling atomic.Bool
	// The inherited control pipe has no copies in the workload. EOF tears
	// the namespace down immediately, including while cancellation drains.
	go func() {
		command, err := readControl(control)
		if err == nil && command == linuxSandboxCancel {
			cancelling.Store(true)
			go func() {
				<-commandStarted
				// PID 1 can signal all its namespace descendants, including
				// ones in separate sessions, without targeting host processes.
				if err := unix.Kill(-1, unix.SIGTERM); err != nil && !errors.Is(err, unix.ESRCH) {
					os.Exit(125)
				}
			}()
			_, _ = readControl(control)
		}
		os.Exit(125)
	}()

	command := exec.Command(payload.Path, payload.Args...)
	command.Dir = payload.Dir
	command.Env = payload.Env
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, stderr
	command.ExtraFiles = extraFiles
	if err := command.Start(); err != nil {
		return 0, fmt.Errorf("start sandboxed command: %w", err)
	}
	close(commandStarted)
	closeFiles(extraFiles...)
	if _, err := status.Write([]byte{linuxSandboxStarted}); err != nil {
		return 0, err
	}
	_ = stderr.Close()
	code := 0
	if err := command.Wait(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 0, err
		}
		wait, ok := exit.Sys().(syscall.WaitStatus)
		if ok && wait.Signaled() {
			code = 128 + int(wait.Signal())
		} else {
			code = exit.ExitCode()
		}
	}
	live, err := linuxNamespaceHasLiveDescendants(cancelling.Load())
	if err != nil {
		return 0, err
	}
	marker := byte(linuxSandboxComplete)
	if live {
		marker = linuxSandboxDescendantLeak
	}
	if _, err := status.Write([]byte{marker}); err != nil {
		return 0, err
	}
	return code, nil
}

// linuxSandboxExtraFiles opens the command's extra files, which Bubblewrap
// passed on right after the bind descriptors. They stay private to this init
// until the command starts.
func linuxSandboxExtraFiles(binds, count int) ([]*os.File, error) {
	if count < 0 || count > maxCommandExtraFiles {
		return nil, fmt.Errorf("sandboxed command has %d extra files, at most %d are supported", count, maxCommandExtraFiles)
	}
	files := make([]*os.File, count)
	for index := range files {
		fd := linuxFirstBindFD + binds + index
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			closeFiles(files[:index]...)
			return nil, fmt.Errorf("open sandboxed command extra file %d: %w", index, err)
		}
		files[index] = os.NewFile(uintptr(fd), fmt.Sprintf("sandbox-extra-file-%d", index))
	}
	return files, nil
}

func linuxNamespaceHasLiveDescendants(wait bool) (bool, error) {
	flags := unix.WALL | unix.WNOHANG
	if wait {
		flags = unix.WALL
	}
	for {
		pid, err := unix.Wait4(-1, nil, flags, nil)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.ECHILD):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("check sandbox descendants: %w", err)
		case pid == 0:
			return true, nil
		}
	}
}

func linuxSandboxSocketPair() (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "sandbox-proxy-host"), os.NewFile(uintptr(fds[1]), "sandbox-proxy-namespace"), nil
}

func linuxRelayConn(file *os.File) (*net.UnixConn, error) {
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, fmt.Errorf("open sandbox proxy relay: %w", err)
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("sandbox proxy relay is not a Unix socket")
	}
	return unixConn, nil
}

// sendLinuxRelayConnections passes each accepted connection to the other end
// of the relay, tagged with the index of its target: the init passes the
// command's outbound connections to the guardian, and the guardian passes
// inbound ones to the init. Once the relay is gone it closes the listener,
// so later connections are refused rather than left waiting.
func sendLinuxRelayConnections(listener *net.TCPListener, relay *net.UnixConn, target byte) {
	defer listener.Close()
	for {
		conn, err := listener.AcceptTCP()
		if err != nil {
			return
		}
		file, err := conn.File()
		_ = conn.Close()
		if err != nil {
			continue
		}
		_, _, err = relay.WriteMsgUnix([]byte{target}, unix.UnixRights(int(file.Fd())), nil)
		_ = file.Close()
		if err != nil {
			return
		}
	}
}

// serveLinuxSandboxRelay runs the guardian's end of the relay. It connects
// each namespace connection to its tagged host target and, with an inbound
// listener, hands each host connection to the namespace.
func serveLinuxSandboxRelay(file *os.File, targets []linuxRelayTarget, inbound *net.TCPListener) {
	relay, err := linuxRelayConn(file)
	_ = file.Close()
	if err != nil {
		return
	}
	defer relay.Close()
	if inbound != nil {
		go sendLinuxRelayConnections(inbound, relay, 0)
	}
	// Each target has its own limit, so connections to one granted port
	// cannot starve the broker or another port.
	active := make([]linuxRelaySlots, len(targets))
	for index := range active {
		active[index] = make(linuxRelaySlots, linuxRelayStreams)
	}
	receiveLinuxRelayConnections(relay, func(index byte, client *os.File) bool {
		if int(index) >= len(targets) {
			return false
		}
		target := targets[index]
		return active[index].run(func() { forwardLinuxRelayStream(client, target) })
	})
}

// deliverLinuxInboundConnections connects each host connection the guardian
// passes to the command's listener on port, on either loopback address.
func deliverLinuxInboundConnections(relay *net.UnixConn, port int) {
	target := linuxRelayTarget{
		network: "tcp", address: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		alternate: net.JoinHostPort("::1", strconv.Itoa(port)),
	}
	slots := make(linuxRelaySlots, linuxRelayStreams)
	receiveLinuxRelayConnections(relay, func(index byte, client *os.File) bool {
		return index == 0 && slots.run(func() { forwardLinuxRelayStream(client, target) })
	})
}

// linuxRelayStreams bounds the connections one relay target carries at once.
const linuxRelayStreams = 32

type linuxRelaySlots chan struct{}

// run starts forward if a slot is free.
func (slots linuxRelaySlots) run(forward func()) bool {
	select {
	case slots <- struct{}{}:
		go func() {
			defer func() { <-slots }()
			forward()
		}()
		return true
	default:
		return false
	}
}

// receiveLinuxRelayConnections reads connections tagged with a target index
// until the relay closes. accept takes ownership of a connection it accepts;
// one it refuses is closed.
func receiveLinuxRelayConnections(relay *net.UnixConn, accept func(byte, *os.File) bool) {
	packet := make([]byte, 1)
	control := make([]byte, unix.CmsgSpace(4))
	for {
		_, controlLen, flags, _, err := relay.ReadMsgUnix(packet, control)
		if err != nil {
			return
		}
		messages, err := unix.ParseSocketControlMessage(control[:controlLen])
		if err != nil {
			return
		}
		for _, message := range messages {
			fds, err := unix.ParseUnixRights(&message)
			if err != nil {
				continue
			}
			for _, fd := range fds {
				unix.CloseOnExec(fd)
				client := os.NewFile(uintptr(fd), "sandbox-relay-connection")
				if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || !accept(packet[0], client) {
					_ = client.Close()
				}
			}
		}
	}
}

func forwardLinuxRelayStream(file *os.File, target linuxRelayTarget) {
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return
	}
	defer conn.Close()
	peer, err := net.DialTimeout(target.network, target.address, 2*time.Second)
	if err != nil && target.alternate != "" {
		peer, err = net.DialTimeout(target.network, target.alternate, 2*time.Second)
	}
	if err != nil {
		return
	}
	defer peer.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(peer, conn)
		// Both endpoint kinds are stream sockets that can half-close.
		_ = peer.(interface{ CloseWrite() error }).CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(conn, peer)
	_ = conn.Close()
	<-done
}
