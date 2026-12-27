package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/foldergate"
	"kingdom/internal/processguardian"
)

const (
	defaultCommandTimeoutMillis = 120_000
	commandOutputLimit          = 64 << 10
	commandCancelLimit          = 10 * time.Second
)

// commandInput is the plugin's report of one managed shell tool call.
type commandInput struct {
	Identity  providerexecution.RequestIdentity `json:"identity"`
	MessageID string                            `json:"messageID"`
	CallID    string                            `json:"callID"`
	Command   string                            `json:"command"`
	Cwd       string                            `json:"cwd"`
	Timeout   int64                             `json:"timeout"`
	ToolInput json.RawMessage                   `json:"toolInput"`
}

type commandResult struct {
	Output string `json:"output"`
	// Notice tells the agent what the output alone does not show.
	Notice    string `json:"notice"`
	Exit      int    `json:"exit"`
	GuardID   string `json:"guardID"`
	Quiescent bool   `json:"quiescent"`
	Truncated bool   `json:"truncated"`
}

// commandRegistration binds a request to the canonical callbacks that persist
// its command guardians.
type commandRegistration struct {
	workspace string
	// scratch is the request's temporary directory, shared by its commands;
	// home is the run's home directory, shared by every command of the run.
	scratch    string
	home       string
	ownership  func(context.Context, CommandGuardianOwnership) error
	quiescence func(context.Context, CommandGuardianQuiescence) error
	calls      map[string]*commandCall
	turns      workspaceTurns
	// files holds the grants of file tools that have not reported their end.
	files map[string]struct{}
}

type commandCall struct {
	done   chan struct{}
	cancel context.CancelFunc
	result commandResult
	err    error
	// resolved means the claim is durably closed against the command's
	// quiescent guardian, whatever the command's own outcome was.
	resolved bool
}

// commandBridge runs managed shell calls under Kingdom's process guardian. A
// command is claimed durably before anything starts, and a claim whose outcome
// is unknown after a restart is never run again.
type commandBridge struct {
	authority *providerrequest.Authority
	runner    GuardianRunner
	env       []string
	sandbox   commandSandboxConfig
	// gates keep a folder's commands apart from its dependency installs.
	gates *foldergate.Gates

	mu            sync.Mutex
	registrations map[providerexecution.RequestIdentity]*commandRegistration
}

func newCommandBridge(authority *providerrequest.Authority, runner GuardianRunner, env []string, sandbox commandSandboxConfig) *commandBridge {
	return &commandBridge{
		authority: authority, runner: runner, env: processguardian.ShellLocaleEnvironment(env),
		sandbox: sandbox, gates: foldergate.New(), registrations: map[providerexecution.RequestIdentity]*commandRegistration{},
	}
}

func (b *commandBridge) register(identity providerexecution.RequestIdentity, registration *commandRegistration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.registrations[identity]; exists {
		return fmt.Errorf("command request is already registered")
	}
	registration.calls, registration.files = map[string]*commandCall{}, map[string]struct{}{}
	b.registrations[identity] = registration
	return nil
}

func (b *commandBridge) unregister(identity providerexecution.RequestIdentity) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.registrations, identity)
}

func (b *commandBridge) registration(identity providerexecution.RequestIdentity) *commandRegistration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.registrations[identity]
}

// admitFileTool admits a file tool whose paths are inside the workspace. Its
// turn lasts until finishFileTool, so no command can change what was checked.
func (b *commandBridge) admitFileTool(ctx context.Context, call providerrequest.ToolCall, paths []string) (providerrequest.Grant, error) {
	registration := b.registration(call.Identity)
	// A request without commands has nothing to wait for.
	if registration != nil {
		if err := registration.turns.take(ctx, fileTools); err != nil {
			return providerrequest.Grant{}, err
		}
	}
	err := checkFileTool(call.Identity.Location, call.Tool, paths)
	// Without commands, an agent only meets links the project already had.
	if err == nil && registration != nil && (call.Tool == "grep" || call.Tool == "glob") {
		err = checkSearchIgnoreFiles(call.Identity.Location, paths)
	}
	var grant providerrequest.Grant
	if err == nil {
		grant, err = b.authority.AdmitTool(ctx, call)
	}
	if registration == nil {
		return grant, err
	}
	if err != nil || !grant.Execute {
		registration.turns.leave()
		return grant, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	registration.files[grant.ID] = struct{}{}
	return grant, nil
}

// finishFileTool ends a file tool's turn once, however often its end is reported.
func (b *commandBridge) finishFileTool(identity providerexecution.RequestIdentity, grantID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	registration := b.registrations[identity]
	if registration == nil {
		return
	}
	if _, running := registration.files[grantID]; running {
		delete(registration.files, grantID)
		registration.turns.leave()
	}
}

// invoke claims the exact tool call, then runs it once. Replays join the
// running call or return its recorded result.
func (b *commandBridge) invoke(ctx context.Context, in commandInput) (commandResult, error) {
	if in.MessageID == "" || in.CallID == "" || strings.TrimSpace(in.Command) == "" || in.Timeout < 0 || in.Timeout > int64(time.Duration(1<<63-1)/time.Millisecond) {
		return commandResult{}, fmt.Errorf("invalid managed command")
	}
	registration := b.registration(in.Identity)
	if registration == nil {
		return commandResult{}, fmt.Errorf("command request is not registered")
	}
	// The folder's gate is taken first: a dependency install may hold it
	// for a while, and no turn waits behind it.
	releaseFolder, err := b.gates.Share(ctx, registration.workspace)
	if err != nil {
		return commandResult{}, err
	}
	if err := registration.turns.take(ctx, shellCommands); err != nil {
		releaseFolder()
		return commandResult{}, err
	}
	started := false
	defer func() {
		if !started {
			registration.turns.leave()
			releaseFolder()
		}
	}()
	directory, err := resolveCommandDirectory(registration.workspace, in.Cwd)
	if err != nil {
		return commandResult{}, err
	}
	if err := requireShellInput(in, registration.workspace, directory); err != nil {
		return commandResult{}, err
	}
	in.Cwd = directory
	b.mu.Lock()
	if b.registrations[in.Identity] != registration {
		b.mu.Unlock()
		return commandResult{}, fmt.Errorf("command request is not registered")
	}
	// Claiming under the lock keeps a concurrent replay from observing a claim
	// that has no running call yet.
	claim, err := b.authority.ClaimCommand(ctx, providerrequest.ToolCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: "shell", Input: in.ToolInput})
	if err != nil {
		b.mu.Unlock()
		return commandResult{}, err
	}
	key := in.MessageID + "\x00" + in.CallID
	call := registration.calls[key]
	if !claim.Execute {
		b.mu.Unlock()
		if call == nil {
			return commandResult{}, fmt.Errorf("command outcome is unknown after a restart and will not run again")
		}
		return awaitCommand(ctx, call)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	call = &commandCall{done: make(chan struct{}), cancel: cancel}
	registration.calls[key] = call
	b.mu.Unlock()
	started = true
	go b.execute(runCtx, in, claim, registration, call, releaseFolder)
	return awaitCommand(ctx, call)
}

// requireShellInput ensures the guarded command is exactly what the stock tool
// call asked for, so the projected tool and the durable claim stay comparable.
func requireShellInput(in commandInput, workspace, directory string) error {
	var input struct {
		Command    string `json:"command"`
		Workdir    string `json:"workdir"`
		Timeout    *int64 `json:"timeout"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(in.ToolInput, &input); err != nil {
		return fmt.Errorf("managed command input is invalid")
	}
	timeout := int64(defaultCommandTimeoutMillis)
	if input.Timeout != nil {
		timeout = *input.Timeout
	}
	workdir, err := resolveCommandDirectory(workspace, input.Workdir)
	if err != nil {
		return err
	}
	if input.Background || input.Command != in.Command || timeout != in.Timeout || workdir != directory {
		return fmt.Errorf("managed command differs from its tool input")
	}
	return nil
}

// resolveCommandDirectory permits existing directories inside the workspace,
// including aliases that resolve there.
func resolveCommandDirectory(workspace, directory string) (string, error) {
	_, resolved, err := resolveWorkspacePath(workspace, directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("inspect managed command directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("managed command directory is not a directory: %s", directory)
	}
	return resolved, nil
}

func awaitCommand(ctx context.Context, call *commandCall) (commandResult, error) {
	select {
	case <-call.done:
		return call.result, call.err
	case <-ctx.Done():
		return commandResult{}, ctx.Err()
	}
}

// execute runs a claimed command. Its turn and its folder's gate are
// released once it is proven stopped, and kept if it may still run.
func (b *commandBridge) execute(ctx context.Context, in commandInput, claim providerrequest.CommandClaim, registration *commandRegistration, call *commandCall, releaseFolder func()) {
	defer close(call.done)
	defer call.cancel()
	timeout := time.Duration(in.Timeout) * time.Millisecond
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	ordinal := int(claim.Ordinal)
	started := time.Now().UTC().Format(time.RFC3339Nano)
	var handle processguardian.Handle
	var result processguardian.Result
	defer func() {
		if result.Quiescent {
			registration.turns.leave()
			releaseFolder()
		} else {
			registration.turns.abandon()
		}
	}()
	sandbox, err := b.sandbox.prepare(ctx, registration.workspace, in.Cwd, claim, registration.scratch, registration.home)
	if err == nil {
		defer func() { sandbox.close(result) }()
		command := shellCommand(in.Command, in.Cwd, b.env)
		command.Sandbox = &sandbox.spec
		handle, err = b.runner.Start(ctx, command, func(ctx context.Context, ownership processguardian.Ownership) error {
			return registration.ownership(ctx, CommandGuardianOwnership{CommandOrdinal: ordinal, StartedAt: started, AcknowledgedAt: time.Now().UTC().Format(time.RFC3339Nano), Ownership: ownership})
		})
	}
	if err == nil {
		call.result.Output, call.result.Truncated, result, err = superviseCommand(ctx, handle)
	} else {
		var launch *processguardian.LaunchError
		if errors.As(err, &launch) {
			result = launch.Result
		} else {
			// Any setup failure before the guardian acknowledges ownership
			// leaves the sandbox payload gated.
			result.Quiescent = true
		}
		if result.Quiescent && errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded) {
			err = errors.New(timeoutNotice(timeout))
		}
		if launch == nil || !launch.OwnershipPersisted {
			// The guardian stops its tree before releasing the command whenever
			// its ownership was not acknowledged and persisted, so the command
			// never ran. The claim closes only if no guardian row exists, which
			// excludes a commit whose outcome was merely reported as an error.
			if abortErr := b.authority.AbortCommand(context.Background(), in.Identity, claim.ID, claim.Digest); abortErr != nil {
				err = errors.Join(err, fmt.Errorf("abort command claim: %w", abortErr))
			} else {
				call.resolved = true
			}
			call.err = err
			return
		}
	}
	call.result.Exit, call.result.GuardID, call.result.Quiescent = result.ExitCode, result.GuardID, result.Quiescent
	call.result.Notice = commandNotice(result, errors.Is(ctx.Err(), context.DeadlineExceeded), timeout, call.result.Truncated)
	if result.GuardID == "" || !result.Quiescent {
		call.err = errors.Join(err, fmt.Errorf("command quiescence is unproved"))
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if ingestErr := registration.quiescence(context.Background(), CommandGuardianQuiescence{CommandOrdinal: ordinal, ExitedAt: now, QuiescentAt: now, Result: result}); ingestErr != nil {
		err = errors.Join(err, fmt.Errorf("record command quiescence: %w", ingestErr))
	} else if completeErr := b.authority.CompleteCommand(context.Background(), in.Identity, claim.ID, claim.Digest, result.GuardID); completeErr != nil {
		err = errors.Join(err, fmt.Errorf("complete command claim: %w", completeErr))
	} else {
		call.resolved = true
	}
	call.err = err
}

// commandNotice describes how a command ended. The agent decides what to do
// about a timeout, a failure, or incomplete output, so it must be told. A
// command that succeeded with its whole output needs no notice.
func commandNotice(result processguardian.Result, deadlinePassed bool, timeout time.Duration, truncated bool) string {
	ending := fmt.Sprintf("Exited with code %d.", result.ExitCode)
	if result.ExitSignal != 0 {
		ending = fmt.Sprintf("Killed by signal %d.", result.ExitSignal)
	}
	var notices []string
	switch {
	case result.FailureCode == processguardian.FailureCancelled && deadlinePassed:
		notices = append(notices, timeoutNotice(timeout))
	case result.FailureCode == processguardian.FailureDescendantLeak:
		notices = append(notices, ending, "Processes it left running were stopped.")
	case result.FailureCode != "":
		notices = append(notices, "Stopped before it finished: "+result.FailureText)
	case result.ExitCode != 0 || result.ExitSignal != 0:
		notices = append(notices, ending)
	}
	if truncated {
		notices = append(notices, "The output was too long and was cut off.")
	}
	return strings.Join(notices, " ")
}

func timeoutNotice(timeout time.Duration) string {
	return fmt.Sprintf("Timed out after %g s and was stopped. The output may be incomplete. Use a larger timeout if the command needs more time.", timeout.Seconds())
}

// shellCommand runs the model's command line with the platform shell.
func shellCommand(line, directory string, env []string) processguardian.Command {
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			systemRoot = `C:\Windows`
		}
		return processguardian.Command{Path: filepath.Join(systemRoot, "System32", "cmd.exe"), Args: []string{"/D", "/C", line}, Dir: directory, Env: env}
	}
	return processguardian.Command{Path: "/bin/sh", Args: []string{"-c", line}, Dir: directory, Env: env}
}

// superviseCommand drains bounded output and cancels the command tree when its
// context ends, returning only after the guardian reports a result.
func superviseCommand(ctx context.Context, handle processguardian.Handle) (string, bool, processguardian.Result, error) {
	_ = handle.Stdin().Close()
	finished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancelCtx, cancel := context.WithTimeout(context.Background(), commandCancelLimit)
			defer cancel()
			_ = handle.Cancel(cancelCtx)
		case <-finished:
		}
	}()
	var stdout, stderr []byte
	var stdoutTruncated, stderrTruncated bool
	var drains sync.WaitGroup
	drains.Add(2)
	drain := func(reader io.ReadCloser, target *[]byte, truncated *bool) {
		defer drains.Done()
		defer reader.Close()
		*target, _ = io.ReadAll(io.LimitReader(reader, commandOutputLimit))
		discarded, _ := io.Copy(io.Discard, reader)
		*truncated = discarded > 0
	}
	go drain(handle.Stdout(), &stdout, &stdoutTruncated)
	go drain(handle.Stderr(), &stderr, &stderrTruncated)
	result, err := handle.Wait(context.Background())
	close(finished)
	drains.Wait()
	return string(stdout) + string(stderr), stdoutTruncated || stderrTruncated, result, err
}

// cancel closes the request's admission, then stops and joins every command it
// has already claimed. A command that ends because of the cancellation is
// resolved; one whose guardian closure is unproved is reported and stays as
// resource debt for settlement.
func (b *commandBridge) cancel(ctx context.Context, identity providerexecution.RequestIdentity) error {
	if err := b.authority.CloseAdmission(ctx, identity); err != nil {
		return err
	}
	b.mu.Lock()
	var calls []*commandCall
	if registration, ok := b.registrations[identity]; ok {
		for _, call := range registration.calls {
			call.cancel()
			calls = append(calls, call)
		}
	}
	b.mu.Unlock()
	var unresolved []error
	for _, call := range calls {
		select {
		case <-call.done:
			if !call.resolved {
				unresolved = append(unresolved, call.err)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.Join(unresolved...)
}
