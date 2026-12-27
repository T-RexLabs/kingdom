package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/guardedshell"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/execution/workspacepaths"
)

const defaultCommandTimeoutMillis = 120_000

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
	runner    guardedshell.Runner
	sandbox   guardedshell.SandboxConfig

	mu            sync.Mutex
	registrations map[providerexecution.RequestIdentity]*commandRegistration
}

func newCommandBridge(authority *providerrequest.Authority, runner GuardianRunner, env []string, sandbox guardedshell.SandboxConfig) *commandBridge {
	return &commandBridge{
		authority:     authority,
		runner:        guardedshell.NewRunner(authority, runner, env, sandbox),
		sandbox:       sandbox,
		registrations: map[providerexecution.RequestIdentity]*commandRegistration{},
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
func (b *commandBridge) admitFileTool(ctx context.Context, call providerrequest.NativeCall, paths []string) (providerrequest.Grant, error) {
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
		grant, err = b.authority.AdmitNative(ctx, call)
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
	if err := registration.turns.take(ctx, shellCommands); err != nil {
		return commandResult{}, err
	}
	started := false
	defer func() {
		if !started {
			registration.turns.leave()
		}
	}()
	directory, err := workspacepaths.Directory(registration.workspace, in.Cwd)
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
	claim, err := b.authority.ClaimCommand(ctx, providerrequest.NativeCall{Identity: in.Identity, MessageID: in.MessageID, CallID: in.CallID, Tool: "shell", Input: in.ToolInput})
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
	go b.execute(runCtx, in, claim, registration, call)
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
	workdir, err := workspacepaths.Directory(workspace, input.Workdir)
	if err != nil {
		return err
	}
	if input.Background || input.Command != in.Command || timeout != in.Timeout || workdir != directory {
		return fmt.Errorf("managed command differs from its tool input")
	}
	return nil
}

func awaitCommand(ctx context.Context, call *commandCall) (commandResult, error) {
	select {
	case <-call.done:
		return call.result, call.err
	case <-ctx.Done():
		return commandResult{}, ctx.Err()
	}
}

func (b *commandBridge) execute(ctx context.Context, in commandInput, claim providerrequest.CommandClaim, registration *commandRegistration, call *commandCall) {
	defer close(call.done)
	defer call.cancel()
	out, err := b.runner.Run(ctx, guardedshell.ClaimedCommand{
		Identity:   in.Identity,
		Claim:      claim,
		Line:       in.Command,
		Directory:  in.Cwd,
		Workspace:  registration.workspace,
		Scratch:    registration.scratch,
		Home:       registration.home,
		Timeout:    time.Duration(in.Timeout) * time.Millisecond,
		Ownership:  registration.ownership,
		Quiescence: registration.quiescence,
	})
	call.result = commandResult{
		Output:    out.Output,
		Notice:    out.Notice,
		Exit:      out.Exit,
		GuardID:   out.GuardID,
		Quiescent: out.Quiescent,
		Truncated: out.Truncated,
	}
	call.resolved = out.Resolved
	call.err = err
	if out.SafeToReleaseTurn {
		registration.turns.leave()
	} else {
		registration.turns.abandon()
	}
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
