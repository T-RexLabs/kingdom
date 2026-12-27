//go:build darwin || linux

package processguardian

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// macOSSandboxToken marks a command tree that is identified by its sandbox. The
// guard ID that follows names the sandbox.
const macOSSandboxToken = "macos-sandbox/"

func platformSupported() bool { return true }

func configureGuardianProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func runGuardian(specFile, control, status, stdout, stderr, childStdin *os.File) error {
	defer closeFiles(specFile, control, status, stdout, stderr, childStdin)
	var spec wireSpec
	if err := readFrame(specFile, &spec); err != nil {
		return fmt.Errorf("read launch specification: %w", err)
	}
	if err := validateWireSpec(spec); err != nil {
		return err
	}
	extraFiles, err := guardianExtraFiles(spec)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: err.Error()})
	}
	// Only the command keeps its extra files. The guardian's copies close as
	// soon as a launcher holds them.
	defer closeFiles(extraFiles...)
	reservation, err := guardianReservation(spec)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: err.Error()})
	}
	defer closeFiles(reservation...)
	inbound, err := holdInboundAddresses(spec)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: err.Error()})
	}
	defer inbound.close()
	if spec.Command.Sandbox != nil {
		if handled, err := runNativeUnixGuardian(spec, control, status, stdout, stderr, childStdin, extraFiles, reservation); handled {
			return err
		}
	}

	releaseRead, releaseWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	execStatusRead, execStatusWrite, err := os.Pipe()
	if err != nil {
		closeFiles(releaseRead, releaseWrite)
		return err
	}
	gate := exec.Command(os.Args[0], HiddenGateMode)
	gate.Stdin = newWireSpecReader(spec)
	gate.Stdout = stdout
	gate.Stderr = stderr
	gate.ExtraFiles = append([]*os.File{releaseRead, execStatusWrite, childStdin}, extraFiles...)
	gate.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := gate.Start(); err != nil {
		closeFiles(releaseRead, releaseWrite, execStatusRead, execStatusWrite)
		return fmt.Errorf("start gated provider: %w", err)
	}
	_ = releaseRead.Close()
	_ = execStatusWrite.Close()
	_ = childStdin.Close()
	closeFiles(extraFiles...)
	guardianIdentity, err := processIdentityToken(os.Getpid())
	if err != nil {
		_ = releaseWrite.Close()
		_ = gate.Wait()
		return fmt.Errorf("identify guardian process: %w", err)
	}
	childIdentity, err := processIdentityToken(gate.Process.Pid)
	if err != nil {
		_ = releaseWrite.Close()
		_ = gate.Wait()
		return fmt.Errorf("identify gated provider process: %w", err)
	}
	treeIdentity := childIdentity
	if spec.Command.Sandbox != nil {
		treeIdentity = macOSSandboxToken + spec.GuardID
	}
	ownership := Ownership{GuardID: spec.GuardID, GuardianPID: os.Getpid(), GuardianIdentityToken: guardianIdentity, ChildPID: gate.Process.Pid, ChildIdentityToken: childIdentity, TreeID: gate.Process.Pid, TreeIdentityToken: treeIdentity, Platform: "unix_process_group", QuiescenceCapability: spec.Capability}
	if len(reservation) > 0 {
		// The port owners may stop at any time. Keep every granted port
		// reserved until the native command group is proven absent, so no
		// Seatbelt port grant can pass to another listener.
		defer func() {
			closeFiles(stdout, stderr, childStdin)
			for {
				absent, _ := acknowledgedTreeAbsent(ownership)
				if absent {
					return
				}
				time.Sleep(250 * time.Millisecond)
			}
		}()
	}
	if err := writeFrame(status, wireStatus{Type: "ownership", Ownership: ownership}); err != nil {
		_ = stopGuardedTree(ownership, spec)
		_ = gate.Wait()
		return fmt.Errorf("write ownership acknowledgement: %w", err)
	}

	command, readErr := readControl(control)
	if readErr != nil || (command != 'R' && command != 'D') {
		_ = releaseWrite.Close()
		result := waitAndQuiesce(gate, ownership, spec, true, "launch_aborted", "provider launch gate was not released")
		result.EvidenceSHA256, result.EvidenceJSON, _ = publishEvidence(spec, result)
		_ = writeFrame(status, wireStatus{Type: "result", Result: result})
		return nil
	}
	spec.Durable = command == 'D'
	if _, err := releaseWrite.Write([]byte{'R'}); err != nil {
		_ = releaseWrite.Close()
		result := waitAndQuiesce(gate, ownership, spec, true, "release_failed", err.Error())
		result.EvidenceSHA256, result.EvidenceJSON, _ = publishEvidence(spec, result)
		_ = writeFrame(status, wireStatus{Type: "result", Result: result})
		return nil
	}
	_ = releaseWrite.Close()
	var controlDone <-chan struct{}
	var execErr error
	if spec.Command.Sandbox == nil {
		execErr = awaitUnixExec(execStatusRead, false)
	} else {
		controlDone = awaitUnixOwnerStop(control)
		execDone := make(chan error, 1)
		go func() { execDone <- awaitUnixExec(execStatusRead, true) }()
		select {
		case <-controlDone:
			_ = execStatusRead.Close()
			_ = gate.Process.Kill()
			result := waitAndQuiesce(gate, ownership, spec, true, FailureCancelled, "guardian owner requested cancellation")
			result.EvidenceSHA256, result.EvidenceJSON, _ = publishEvidence(spec, result)
			return writeFrame(status, wireStatus{Type: "result", Result: result})
		case execErr = <-execDone:
		}
	}
	if execErr != nil {
		_ = execStatusRead.Close()
		code := "provider_exec_failed"
		if errors.Is(execErr, errNativeSandboxSetup) {
			code = "sandbox_setup_failed"
			_ = gate.Process.Kill()
		}
		result := waitAndQuiesce(gate, ownership, spec, true, code, execErr.Error())
		result.EvidenceSHA256, result.EvidenceJSON, _ = publishEvidence(spec, result)
		_ = writeFrame(status, wireStatus{Type: "result", Result: result})
		return nil
	}
	_ = execStatusRead.Close()
	if err := writeFrame(status, wireStatus{Type: "started"}); err != nil {
		_ = stopGuardedTree(ownership, spec)
		_ = gate.Wait()
		return err
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- gate.Wait() }()
	if controlDone == nil {
		controlDone = awaitUnixOwnerStop(control)
	}
	var waitErr error
	forced := false
	failureCode := ""
	failureText := ""
	stopped := false
	select {
	case detail := <-inbound.failed():
		forced = true
		failureCode = FailureInboundPortExposed
		failureText = detail
		stopped = stopGuardedTree(ownership, spec) == nil
		waitErr = <-waitDone
	case waitErr = <-waitDone:
		if stopped, _ = acknowledgedTreeAbsent(ownership); !stopped {
			forced = true
			failureCode = FailureDescendantLeak
			failureText = "provider leader exited while its process tree remained alive"
			stopped = stopGuardedTree(ownership, spec) == nil
		}
	case <-controlDone:
		forced = true
		failureCode = FailureCancelled
		failureText = "guardian owner requested cancellation"
		stopped = stopGuardedTree(ownership, spec) == nil
		waitErr = <-waitDone
	}
	result := resultFromWait(ownership, waitErr, forced, failureCode, failureText)
	if !stopped {
		// The last processes may have ended just after the limit.
		stopped, _ = acknowledgedTreeAbsent(ownership)
	}
	result.Quiescent = stopped
	if !result.Quiescent {
		result.FailureCode = "process_tree_unproven"
		result.FailureText = "provider process tree did not become absent"
	}
	if evidenceSHA256, evidenceJSON, err := publishEvidence(spec, result); err != nil {
		result.Quiescent = false
		result.FailureCode = "quiescence_evidence_failed"
		result.FailureText = err.Error()
	} else {
		result.EvidenceSHA256 = evidenceSHA256
		result.EvidenceJSON = evidenceJSON
	}
	if err := writeFrame(status, wireStatus{Type: "result", Result: result}); err != nil {
		return err
	}
	return nil
}

var errNativeSandboxSetup = errors.New("native sandbox setup failed before the command ran")

const maxNativeSandboxSetupDetail = 1024

func awaitUnixExec(status io.Reader, sandboxed bool) error {
	var marker [1]byte
	if sandboxed {
		if _, err := io.ReadFull(status, marker[:]); err != nil {
			return errNativeSandboxSetup
		}
		if marker[0] == 'E' {
			detail, err := io.ReadAll(io.LimitReader(status, maxNativeSandboxSetupDetail))
			if err == nil && len(detail) > 0 {
				return fmt.Errorf("%w: %s", errNativeSandboxSetup, detail)
			}
		}
		if marker[0] != 'S' {
			return errNativeSandboxSetup
		}
	}
	if n, err := status.Read(marker[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("provider command failed before exec")
	}
	return nil
}

func awaitUnixOwnerStop(control io.Reader) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_, _ = readControl(control)
		close(done)
	}()
	return done
}

func runGate(specReader io.Reader, release, childStdin *os.File) error {
	defer closeFiles(release, childStdin)
	if release == nil || childStdin == nil {
		return fmt.Errorf("provider launch gate descriptors are incomplete")
	}
	var spec wireSpec
	if err := readFrame(specReader, &spec); err != nil {
		return err
	}
	if err := validateWireSpec(spec); err != nil {
		return err
	}
	var command [1]byte
	if _, err := io.ReadFull(release, command[:]); err != nil {
		return fmt.Errorf("provider launch gate closed: %w", err)
	}
	if command[0] != 'R' {
		return fmt.Errorf("invalid provider launch gate command")
	}
	if err := unix.Dup2(int(childStdin.Fd()), int(os.Stdin.Fd())); err != nil {
		return fmt.Errorf("connect provider stdin: %w", err)
	}
	// Close the inherited copy through its File now: the loop below frees
	// raw descriptor numbers that the command's extra files then reuse.
	if err := childStdin.Close(); err != nil {
		return fmt.Errorf("close provider stdin descriptor: %w", err)
	}
	if err := syscall.SetNonblock(int(os.Stdin.Fd()), false); err != nil {
		return fmt.Errorf("configure provider stdin: %w", err)
	}
	if err := release.Close(); err != nil {
		return fmt.Errorf("close provider launch gate descriptor: %w", err)
	}
	// Close every nonstandard descriptor before exec except the command's
	// extra files. Inherited guardian control or status descriptors would keep
	// EOF from reaching the parent when the guardian crashes, leaving the
	// provider tree unowned.
	for fd := gateExtraFilesFD; fd < 32; fd++ {
		if fd < gateExtraFilesFD || fd >= gateExtraFilesFD+spec.ExtraFiles {
			_ = syscall.Close(fd)
		}
	}
	if err := arrangeCommandDescriptors(gateExecStatusFD, gateExtraFilesFD, spec.ExtraFiles); err != nil {
		return fmt.Errorf("arrange provider descriptors: %w", err)
	}
	execStatus := os.NewFile(commandExecStatusFD, "provider-exec-status")
	defer execStatus.Close()
	if spec.Command.Sandbox != nil {
		if err := execSandboxedUnixGate(spec, execStatus); err != nil {
			detail := err.Error()
			_, _ = io.WriteString(execStatus, "E"+detail[:min(len(detail), maxNativeSandboxSetupDetail)])
			return err
		}
		return nil
	}
	argv := append([]string{spec.Command.Path}, spec.Command.Args...)
	if err := os.Chdir(spec.Command.Dir); err != nil && spec.Command.Dir != "" {
		_, _ = execStatus.Write([]byte{'F'})
		return err
	}
	if err := keepCommandDescriptors(spec.ExtraFiles); err != nil {
		_, _ = execStatus.Write([]byte{'F'})
		return err
	}
	if err := syscall.Exec(spec.Command.Path, argv, spec.Command.Env); err != nil {
		_, _ = execStatus.Write([]byte{'F'})
		return err
	}
	return nil
}

// The gate inherits its release pipe (3), exec status pipe, the provider's
// stdin (5), and then the command's extra files.
const (
	gateExecStatusFD = 4
	gateExtraFilesFD = 6
)

// commandExecStatusFD holds the exec status pipe above the command's extra
// files, which take descriptors 3, 4, and so on.
const commandExecStatusFD = 3 + maxCommandExtraFiles

// arrangeCommandDescriptors moves the exec status pipe to commandExecStatusFD
// and count extra files from first onto 3, 4, and so on. Every descriptor is
// copied above the final layout first, so no move overwrites a source. All
// placed descriptors stay close-on-exec, so no helper process the gate starts
// gets a copy; keepCommandDescriptors opens the extra files to the command.
func arrangeCommandDescriptors(status, first, count int) error {
	sources := []int{status}
	for index := range count {
		sources = append(sources, first+index)
	}
	copies := make([]int, 0, len(sources))
	defer func() {
		for _, fd := range copies {
			_ = unix.Close(fd)
		}
	}()
	for _, fd := range sources {
		copied, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, commandExecStatusFD+1)
		if err != nil {
			return err
		}
		copies = append(copies, copied)
		_ = unix.Close(fd)
	}
	for index, copied := range copies {
		target := commandExecStatusFD
		if index > 0 {
			target = 2 + index
		}
		if err := unix.Dup2(copied, target); err != nil {
			return err
		}
		if _, err := unix.FcntlInt(uintptr(target), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return err
		}
	}
	return nil
}

// keepCommandDescriptors lets the command's extra files survive exec.
func keepCommandDescriptors(count int) error {
	for fd := 3; fd < 3+count; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return fmt.Errorf("keep command descriptor %d: %w", fd, err)
		}
	}
	return nil
}

func groupAbsent(pgid int) bool {
	err := syscall.Kill(-pgid, syscall.Signal(0))
	return errors.Is(err, syscall.ESRCH)
}

func ManagedProcessAbsent(pid, treeID int, identityToken, treeIdentityToken string) bool {
	absent, err := acknowledgedTreeAbsent(Ownership{
		ChildPID: pid, ChildIdentityToken: identityToken,
		TreeID: treeID, TreeIdentityToken: treeIdentityToken,
	})
	if err != nil {
		return false
	}
	return absent
}

func stopGuardedTree(ownership Ownership, spec wireSpec) error {
	return terminateAcknowledgedTree(ownership, time.Duration(spec.CancelGraceMS)*time.Millisecond, time.Duration(spec.CancelForceMS)*time.Millisecond)
}

func terminateGroup(ownership Ownership, grace, force time.Duration) error {
	absent, err := acknowledgedTreeAbsent(ownership)
	if err != nil {
		return err
	}
	if absent {
		return nil
	}
	if _, err := signalGroup(ownership.TreeID, syscall.SIGTERM); err != nil {
		return err
	}
	absent, err = waitAcknowledgedTreeAbsent(ownership, grace)
	if err != nil {
		return err
	}
	if absent {
		return nil
	}
	// Recheck the leader generation after the grace period. If the old group
	// vanished and its PGID was reused, never force-kill the replacement group.
	absent, err = acknowledgedTreeAbsent(ownership)
	if err != nil {
		return err
	}
	if absent {
		return nil
	}
	refused, err := signalGroup(ownership.TreeID, syscall.SIGKILL)
	if err != nil {
		return err
	}
	absent, err = waitAcknowledgedTreeAbsent(ownership, force)
	if err != nil {
		return err
	}
	if !absent {
		return errors.Join(fmt.Errorf("process group %d did not exit", ownership.TreeID), refused)
	}
	return nil
}

// signalGroup leaves a refused signal (EPERM) to the absence check, and returns
// it as the likely cause if the group stays. macOS also refuses to signal a group
// whose processes have all exited but are not yet reaped.
func signalGroup(pgid int, signal syscall.Signal) (refused, err error) {
	err = syscall.Kill(-pgid, signal)
	switch {
	case err == nil, errors.Is(err, syscall.ESRCH):
		return nil, nil
	case errors.Is(err, syscall.EPERM):
		return fmt.Errorf("signal process group %d: %w", pgid, err), nil
	}
	return nil, err
}

func terminateAcknowledgedTree(ownership Ownership, grace, force time.Duration) error {
	if handled, err := terminateNativeUnixTree(ownership, grace, force); handled {
		return err
	}
	return terminateGroup(ownership, grace, force)
}

func acknowledgedTreeAbsent(ownership Ownership) (bool, error) {
	if absent, handled, err := nativeUnixTreeAbsent(ownership); handled {
		return absent, err
	}
	if ownership.TreeID <= 0 || ownership.ChildPID != ownership.TreeID || ownership.TreeIdentityToken == "" || ownership.ChildIdentityToken != ownership.TreeIdentityToken {
		return false, fmt.Errorf("unix process-group identity is incomplete or inconsistent")
	}
	current, err := processIdentityToken(ownership.TreeID)
	if err == nil {
		matches, identityErr := processIdentityTokensMatch(current, ownership.TreeIdentityToken)
		return identityErr == nil && !matches, identityErr
	}
	if !processIdentityNotFound(err) {
		if groupAbsent(ownership.TreeID) {
			return true, nil
		}
		return false, fmt.Errorf("verify unix process-group generation: %w", err)
	}
	return groupAbsent(ownership.TreeID), nil
}

func waitAcknowledgedTreeAbsent(ownership Ownership, timeout time.Duration) (bool, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		absent, err := acknowledgedTreeAbsent(ownership)
		if err != nil || absent {
			return absent, err
		}
		select {
		case <-deadline.C:
			return acknowledgedTreeAbsent(ownership)
		case <-ticker.C:
		}
	}
}

func resultFromWait(ownership Ownership, waitErr error, forced bool, code, text string) Result {
	result := Result{Ownership: ownership, Forced: forced, FailureCode: code, FailureText: text}
	if waitErr == nil {
		return result
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok {
			result.ExitCode = status.ExitStatus()
			if status.Signaled() {
				result.ExitSignal = int(status.Signal())
			}
		}
		return result
	}
	if result.FailureText == "" {
		result.FailureText = waitErr.Error()
	}
	if result.FailureCode == "" {
		result.FailureCode = "provider_wait_failed"
	}
	return result
}

func waitAndQuiesce(gate *exec.Cmd, ownership Ownership, spec wireSpec, forced bool, code, text string) Result {
	// An unreleased gate exits on release-pipe EOF. Reap it before probing its
	// process group, otherwise a zombie leader can falsely keep the group alive.
	waitErr := gate.Wait()
	_ = stopGuardedTree(ownership, spec)
	returnResult := resultFromWait(ownership, waitErr, forced, code, text)
	returnResult.Quiescent, _ = acknowledgedTreeAbsent(ownership)
	return returnResult
}

func newWireSpecReader(spec wireSpec) io.Reader {
	var buffer bytes.Buffer
	_ = writeFrame(&buffer, spec)
	return &buffer
}
