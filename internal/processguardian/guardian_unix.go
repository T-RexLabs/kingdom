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
	if spec.Command.Sandbox != nil {
		if handled, err := runNativeUnixGuardian(spec, control, status, stdout, stderr, childStdin); handled {
			return err
		}
	}
	reservation, err := guardianReservation(spec)
	if err != nil {
		return writeFrame(status, wireStatus{Type: "error", Error: err.Error()})
	}
	defer closeFiles(reservation)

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
	if identityToken := processIdentityEnvironmentValue(spec.Command.Env); identityToken != "" {
		gate.Env = withProcessIdentityEnvironment(os.Environ(), identityToken)
	}
	gate.Stdin = newWireSpecReader(spec)
	gate.Stdout = stdout
	gate.Stderr = stderr
	gate.ExtraFiles = []*os.File{releaseRead, execStatusWrite, childStdin}
	gate.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := gate.Start(); err != nil {
		closeFiles(releaseRead, releaseWrite, execStatusRead, execStatusWrite)
		return fmt.Errorf("start gated provider: %w", err)
	}
	_ = releaseRead.Close()
	_ = execStatusWrite.Close()
	_ = childStdin.Close()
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
	ownership := Ownership{GuardID: spec.GuardID, GuardianPID: os.Getpid(), GuardianIdentityToken: guardianIdentity, ChildPID: gate.Process.Pid, ChildIdentityToken: childIdentity, TreeID: gate.Process.Pid, TreeIdentityToken: childIdentity, Platform: "unix_process_group", QuiescenceCapability: spec.Capability}
	if reservation != nil {
		// The caller can revoke all proxy traffic immediately. Keep the listening
		// socket owned until the native command group is proven absent, so its
		// Seatbelt port exception cannot transfer to another listener.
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
		_ = terminateGroup(ownership, spec.CancelGraceMS, spec.CancelForceMS)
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
			result := waitAndQuiesce(gate, ownership, spec, true, "provider_cancelled", "guardian owner requested cancellation")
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
		_ = terminateGroup(ownership, spec.CancelGraceMS, spec.CancelForceMS)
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
	select {
	case waitErr = <-waitDone:
		if !groupAbsent(ownership.TreeID) {
			forced = true
			failureCode = "provider_descendant_leak"
			failureText = "provider leader exited while its process group remained alive"
			_ = terminateGroup(ownership, spec.CancelGraceMS, spec.CancelForceMS)
		}
	case <-controlDone:
		forced = true
		failureCode = "provider_cancelled"
		failureText = "guardian owner requested cancellation"
		_ = terminateGroup(ownership, spec.CancelGraceMS, spec.CancelForceMS)
		waitErr = <-waitDone
	}
	result := resultFromWait(ownership, waitErr, forced, failureCode, failureText)
	result.Quiescent = groupAbsent(ownership.TreeID)
	if !result.Quiescent {
		result.FailureCode = "process_tree_unproven"
		result.FailureText = "provider process group did not become absent"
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
	if err := syscall.SetNonblock(int(os.Stdin.Fd()), false); err != nil {
		return fmt.Errorf("configure provider stdin: %w", err)
	}
	if err := release.Close(); err != nil {
		return fmt.Errorf("close provider launch gate descriptor: %w", err)
	}
	execStatus := os.NewFile(4, "provider-exec-status")
	if execStatus == nil {
		return fmt.Errorf("provider exec status descriptor is unavailable")
	}
	defer execStatus.Close()
	// Close every nonstandard descriptor before exec. Inherited guardian control
	// or status descriptors would keep EOF from reaching the parent when the
	// guardian crashes, leaving the provider tree unowned.
	for fd := 5; fd < 32; fd++ {
		_ = syscall.Close(fd)
	}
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
	syscall.CloseOnExec(4)
	if err := syscall.Exec(spec.Command.Path, argv, spec.Command.Env); err != nil {
		_, _ = execStatus.Write([]byte{'F'})
		return err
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
func terminateGroup(ownership Ownership, graceMS, forceMS int64) error {
	absent, err := acknowledgedTreeAbsent(ownership)
	if err != nil {
		return err
	}
	if absent {
		return nil
	}
	if err := syscall.Kill(-ownership.TreeID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	absent, err = waitAcknowledgedTreeAbsent(ownership, time.Duration(graceMS)*time.Millisecond)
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
	if err := syscall.Kill(-ownership.TreeID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	absent, err = waitAcknowledgedTreeAbsent(ownership, time.Duration(forceMS)*time.Millisecond)
	if err != nil {
		return err
	}
	if !absent {
		return fmt.Errorf("process group %d did not exit", ownership.TreeID)
	}
	return nil
}

func terminateAcknowledgedTree(ownership Ownership, grace, force time.Duration) error {
	if handled, err := terminateNativeUnixTree(ownership, grace, force); handled {
		return err
	}
	return terminateGroup(ownership, grace.Milliseconds(), force.Milliseconds())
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
		return current != ownership.TreeIdentityToken, nil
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
	_ = terminateGroup(ownership, spec.CancelGraceMS, spec.CancelForceMS)
	returnResult := resultFromWait(ownership, waitErr, forced, code, text)
	returnResult.Quiescent, _ = acknowledgedTreeAbsent(ownership)
	return returnResult
}

func newWireSpecReader(spec wireSpec) io.Reader {
	var buffer bytes.Buffer
	_ = writeFrame(&buffer, spec)
	return &buffer
}
