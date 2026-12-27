package processguardian

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const linuxNamespaceToken = "linux-pidns/"
const linuxSandboxInit = "/run/kingdom-sandbox/init"

const (
	linuxSandboxReady          = 'S'
	linuxSandboxStarted        = 'R'
	linuxSandboxComplete       = 'Q'
	linuxSandboxDescendantLeak = 'L'
	linuxSandboxCancel         = 'C'
)

type linuxSandboxPayload struct {
	Path string
	Args []string
	Dir  string
	Env  []string
	// Relays are the namespace loopback ports the init serves. The guardian
	// connects each to the host endpoint in targets with the same index.
	Relays []int
	// Inbound is the namespace port where the init delivers each connection
	// the guardian accepts on the same host port.
	Inbound int `json:",omitempty"`
	Binds   []linuxSandboxBind
	// ExtraFiles counts the command's extra files, which Bubblewrap passes on
	// right after the bind descriptors.
	ExtraFiles int
	// targets stay with the guardian and never reach the namespace.
	targets []linuxRelayTarget
}

// linuxRelayTarget is the endpoint behind a relayed connection. alternate,
// if set, is dialed when address refuses: a server may listen on either
// loopback address.
type linuxRelayTarget struct {
	network   string
	address   string
	alternate string
}

type linuxSandboxProcess struct {
	cmd         *exec.Cmd
	control     *os.File
	ready       *os.File
	info        *os.File
	relay       *os.File
	binds       []*os.File
	done        chan struct{}
	waitErr     error
	diagnostics sandboxDiagnostics
}

type sandboxDiagnostics struct {
	data []byte
}

func (b *sandboxDiagnostics) Write(p []byte) (int, error) {
	if remaining := 4096 - len(b.data); remaining > 0 {
		b.data = append(b.data, p[:min(remaining, len(p))]...)
	}
	return len(p), nil
}

func execSandboxedUnixGate(wireSpec, *os.File) error {
	return fmt.Errorf("Linux sandbox requires a namespace guardian")
}

func runNativeUnixGuardian(spec wireSpec, control, status, stdout, stderr, stdin *os.File, extraFiles, reservation []*os.File) (bool, error) {
	return true, runLinuxSandboxGuardian(spec, control, status, stdout, stderr, stdin, extraFiles, reservation)
}

func runLinuxSandboxGuardian(spec wireSpec, control, status, stdout, stderr, stdin *os.File, extraFiles, reservation []*os.File) error {
	executable, err := os.Executable()
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: fmt.Sprintf("resolve Bubblewrap supervisor executable: %v", err)})
	}
	var inbound *net.TCPListener
	if len(reservation) > 0 {
		listener, err := net.FileListener(reservation[0])
		if err != nil {
			return writeFrame(status, wireStatus{Type: "error", Error: fmt.Sprintf("serve the inbound port: %v", err)})
		}
		defer listener.Close()
		inbound = listener.(*net.TCPListener)
	}
	process, err := startLinuxSandbox(executable, spec.Command, extraFiles, inbound, stdin, stdout, stderr)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: err.Error()})
	}
	closeFiles(extraFiles...)
	defer process.close()
	startup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	pid, err := process.namespaceReady(startup)
	cancel()
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: process.setupError(err)})
	}
	childIdentity, err := processIdentityToken(pid)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: fmt.Sprintf("identify Bubblewrap namespace: %v", err)})
	}
	guardianIdentity, err := processIdentityToken(os.Getpid())
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: fmt.Sprintf("identify Bubblewrap guardian: %v", err)})
	}
	ownership := Ownership{
		GuardID: spec.GuardID, GuardianPID: os.Getpid(), GuardianIdentityToken: guardianIdentity,
		ChildPID: pid, ChildIdentityToken: childIdentity, TreeID: pid, TreeIdentityToken: linuxNamespaceToken + childIdentity,
		Platform: "unix_process_group", QuiescenceCapability: spec.Capability,
	}
	if err := writeFrame(status, wireStatus{Type: "ownership", Ownership: ownership}); err != nil {
		return err
	}

	release, readErr := readControl(control)
	if readErr != nil || (release != 'R' && release != 'D') {
		return publishLinuxSandboxResult(status, spec, process, ownership, true, "launch_aborted", "provider launch gate was not released")
	}
	spec.Durable = release == 'D'
	if _, err := process.control.Write([]byte{'R'}); err != nil {
		return publishLinuxSandboxResult(status, spec, process, ownership, true, "release_failed", err.Error())
	}

	ownerDone := make(chan byte, 1)
	go func() {
		command, _ := readControl(control)
		ownerDone <- command
	}()
	started := make(chan error, 1)
	go func() { started <- linuxSandboxMarker(process.ready, linuxSandboxStarted) }()
	select {
	case command := <-ownerDone:
		return cancelLinuxSandbox(status, spec, process, ownership, command)
	case err := <-started:
		if err != nil {
			return publishLinuxSandboxResult(status, spec, process, ownership, true, "sandbox_launch_failed", process.setupError(err))
		}
	}

	if err := writeFrame(status, wireStatus{Type: "started"}); err != nil {
		return publishLinuxSandboxResult(status, spec, process, ownership, true, FailureCancelled, err.Error())
	}
	select {
	case command := <-ownerDone:
		return cancelLinuxSandbox(status, spec, process, ownership, command)
	case <-process.done:
		code, detail := linuxSandboxTerminalFailure(process.ready)
		return publishLinuxSandboxResult(status, spec, process, ownership, code != "", code, detail)
	}
}

func cancelLinuxSandbox(status *os.File, spec wireSpec, process *linuxSandboxProcess, ownership Ownership, ownerCommand byte) error {
	detail := "guardian owner control closed"
	if ownerCommand == linuxSandboxCancel {
		detail = "guardian owner requested cancellation"
		if _, err := process.control.Write([]byte{linuxSandboxCancel}); err == nil {
			grace := time.NewTimer(time.Duration(spec.CancelGraceMS) * time.Millisecond)
			defer grace.Stop()
			select {
			case <-process.done:
			case <-grace.C:
			}
		}
	}
	return publishLinuxSandboxResult(status, spec, process, ownership, true, FailureCancelled, detail)
}

// startLinuxSandbox starts the command's namespace. With an inbound
// listener, the guardian relays each host connection it accepts to the
// command's port until the listener closes.
func startLinuxSandbox(executable string, command Command, extraFiles []*os.File, inbound *net.TCPListener, stdin, stdout, stderr *os.File) (*linuxSandboxProcess, error) {
	bwrap, err := bubblewrapExecutable()
	if err != nil {
		return nil, err
	}
	pidfd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return nil, fmt.Errorf("Bubblewrap sandbox requires Linux PID descriptors: %w", err)
	}
	_ = unix.Close(pidfd)
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		closeFiles(controlRead, controlWrite)
		return nil, err
	}
	infoRead, infoWrite, err := os.Pipe()
	if err != nil {
		closeFiles(controlRead, controlWrite, readyRead, readyWrite)
		return nil, err
	}
	relayHost, relayChild, err := linuxSandboxSocketPair()
	if err != nil {
		closeFiles(controlRead, controlWrite, readyRead, readyWrite, infoRead, infoWrite)
		return nil, err
	}
	filter, err := linuxSandboxFilter()
	if err != nil {
		closeFiles(controlRead, controlWrite, readyRead, readyWrite, infoRead, infoWrite, relayHost, relayChild)
		return nil, err
	}
	defer closeFiles(controlRead, readyWrite, infoWrite, relayChild, filter)
	process := &linuxSandboxProcess{control: controlWrite, ready: readyRead, info: infoRead, relay: relayHost, done: make(chan struct{})}
	args, payload, binds, err := linuxSandboxPlan(executable, command)
	if err != nil {
		closeFiles(controlWrite, readyRead, infoRead, relayHost)
		return nil, err
	}
	process.binds = binds
	process.cmd = exec.Command(bwrap, args...)
	process.cmd.Stdin = stdin
	process.cmd.Stdout = stdout
	process.cmd.Stderr = &process.diagnostics
	process.cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	process.cmd.ExtraFiles = []*os.File{controlRead, readyWrite, relayChild, infoWrite, stderr, filter}
	process.cmd.ExtraFiles = append(process.cmd.ExtraFiles, binds...)
	process.cmd.ExtraFiles = append(process.cmd.ExtraFiles, extraFiles...)
	payload.ExtraFiles = len(extraFiles)
	process.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := process.cmd.Start(); err != nil {
		closeFiles(controlWrite, readyRead, infoRead, relayHost)
		closeFiles(binds...)
		return nil, fmt.Errorf("start Bubblewrap: %w", err)
	}
	go func() {
		process.waitErr = process.cmd.Wait()
		close(process.done)
	}()
	go func() {
		if err := writeFrame(controlWrite, payload); err != nil {
			_ = controlWrite.Close()
		}
	}()
	if len(payload.targets) > 0 || inbound != nil {
		go serveLinuxSandboxRelay(relayHost, payload.targets, inbound)
	} else {
		_ = relayHost.Close()
	}
	return process, nil
}

func (p *linuxSandboxProcess) namespaceReady(ctx context.Context) (int, error) {
	type readiness struct {
		pid int
		err error
	}
	ready := make(chan readiness, 1)
	go func() {
		var info struct {
			ChildPID int `json:"child-pid"`
		}
		decoder := json.NewDecoder(bufio.NewReader(io.LimitReader(p.info, 64<<10)))
		err := decoder.Decode(&info)
		if err == nil && info.ChildPID <= 1 {
			err = fmt.Errorf("Bubblewrap returned no namespace process identity")
		}
		if err == nil {
			err = linuxSandboxMarker(p.ready, linuxSandboxReady)
		}
		ready <- readiness{pid: info.ChildPID, err: err}
	}()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case result := <-ready:
		if result.err == nil {
			closeFiles(p.binds...)
			p.binds = nil
		}
		return result.pid, result.err
	}
}

func linuxSandboxTerminalFailure(status io.Reader) (string, string) {
	marker, err := readControl(status)
	if err != nil {
		return "sandbox_completion_unproved", "Bubblewrap namespace did not acknowledge workload completion"
	}
	switch marker {
	case linuxSandboxComplete:
		return "", ""
	case linuxSandboxDescendantLeak:
		return FailureDescendantLeak, "provider command exited while its Bubblewrap namespace still had descendants"
	default:
		return "sandbox_completion_unproved", "Bubblewrap namespace returned an invalid completion marker"
	}
}

func linuxSandboxMarker(file *os.File, expected byte) error {
	marker, err := readControl(file)
	if err != nil {
		return fmt.Errorf("Bubblewrap worker did not acknowledge sandbox readiness: %w", err)
	}
	if marker != expected {
		return fmt.Errorf("Bubblewrap worker returned an invalid readiness marker")
	}
	return nil
}

func (p *linuxSandboxProcess) setupError(err error) string {
	_ = p.control.Close()
	select {
	case <-p.done:
		if diagnostics := strings.TrimSpace(string(p.diagnostics.data)); diagnostics != "" {
			return "Bubblewrap sandbox setup failed: " + diagnostics
		}
	case <-time.After(time.Second):
	}
	return "Bubblewrap sandbox setup failed: " + err.Error()
}

func (p *linuxSandboxProcess) close() {
	closeFiles(p.control, p.ready, p.info, p.relay)
	closeFiles(p.binds...)
	select {
	case <-p.done:
		return
	case <-time.After(time.Second):
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(time.Second):
	}
}

func publishLinuxSandboxResult(status *os.File, spec wireSpec, process *linuxSandboxProcess, ownership Ownership, forced bool, code, detail string) error {
	if forced {
		_ = process.control.Close()
		_, _ = terminateNativeUnixTree(ownership, 0, time.Duration(spec.CancelForceMS)*time.Millisecond)
	}
	result := Result{Ownership: ownership, Forced: forced, FailureCode: code, FailureText: detail}
	select {
	case <-process.done:
		result = resultFromWait(ownership, process.waitErr, forced, code, detail)
	case <-time.After(time.Duration(spec.CancelForceMS) * time.Millisecond):
		_ = process.cmd.Process.Kill()
	}
	result.Quiescent, _, _ = nativeUnixTreeAbsent(ownership)
	if !result.Quiescent {
		result.FailureCode = "process_tree_unproven"
		result.FailureText = "Bubblewrap PID namespace did not become absent"
	}
	digest, evidence, err := publishEvidence(spec, result)
	if err != nil {
		result.Quiescent = false
		result.FailureCode = "quiescence_evidence_failed"
		result.FailureText = err.Error()
	}
	result.EvidenceSHA256, result.EvidenceJSON = digest, evidence
	return writeFrame(status, wireStatus{Type: "result", Result: result})
}

func probeSandbox(ctx context.Context, executable string) error {
	root, err := os.MkdirTemp("/tmp", "kingdom-bubblewrap-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	workspace, scratch, home := filepath.Join(root, "workspace"), filepath.Join(root, "scratch"), filepath.Join(root, "home")
	for _, directory := range []string{workspace, scratch, home} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			return err
		}
	}
	command := Command{
		Path: "/bin/sh", Args: []string{"-c", "test -n \"$HOME\" && echo probe > workspace-probe && echo probe > \"$HOME/probe\""},
		Dir: workspace, Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home},
	}
	return runLinuxSandboxProbe(ctx, executable, command)
}

func runLinuxSandboxProbe(ctx context.Context, executable string, command Command) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devNull.Close()
	process, err := startLinuxSandbox(executable, command, nil, nil, devNull, devNull, devNull)
	if err != nil {
		return err
	}
	defer process.close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := process.namespaceReady(ctx); err != nil {
		return errors.New(process.setupError(err))
	}
	if _, err := process.control.Write([]byte{'R'}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-process.done:
		if process.waitErr != nil {
			return errors.New(process.setupError(process.waitErr))
		}
		if err := linuxSandboxMarker(process.ready, linuxSandboxStarted); err != nil {
			return err
		}
		if code, detail := linuxSandboxTerminalFailure(process.ready); code != "" {
			return errors.New(detail)
		}
		return nil
	}
}

func nativeUnixTreeAbsent(ownership Ownership) (bool, bool, error) {
	token, ok := strings.CutPrefix(ownership.TreeIdentityToken, linuxNamespaceToken)
	if !ok {
		return false, false, nil
	}
	if ownership.TreeID <= 1 || ownership.TreeID != ownership.ChildPID || token == "" || token != ownership.ChildIdentityToken {
		return false, true, fmt.Errorf("Bubblewrap namespace identity is inconsistent")
	}
	current, err := processIdentityToken(ownership.TreeID)
	if processIdentityNotFound(err) {
		return true, true, nil
	}
	if err != nil {
		return false, true, err
	}
	matches, err := processIdentityTokensMatch(current, token)
	return err == nil && !matches, true, err
}

func terminateNativeUnixTree(ownership Ownership, _ time.Duration, force time.Duration) (bool, error) {
	absent, handled, err := nativeUnixTreeAbsent(ownership)
	if !handled || absent || err != nil {
		return handled, err
	}
	// Pin the PID before signalling. Recheck its generation after opening the
	// descriptor so a recycled PID can never redirect termination.
	pidfd, err := unix.PidfdOpen(ownership.TreeID, 0)
	if errors.Is(err, unix.ESRCH) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("open Bubblewrap namespace process: %w", err)
	}
	defer unix.Close(pidfd)
	absent, _, err = nativeUnixTreeAbsent(ownership)
	if absent || err != nil {
		return true, err
	}
	if err := unix.PidfdSendSignal(pidfd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return true, fmt.Errorf("stop Bubblewrap namespace: %w", err)
	}
	absent, err = waitAcknowledgedTreeAbsent(ownership, force)
	if err == nil && !absent {
		err = fmt.Errorf("Bubblewrap PID namespace did not become absent")
	}
	return true, err
}
