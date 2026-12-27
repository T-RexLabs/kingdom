package guardedshell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/providers/provider"
)

// GuardianRunner starts command trees behind the durable launch gate.
type GuardianRunner interface {
	Start(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error)
}

type Runner struct {
	authority *providerrequest.Authority
	guardian  GuardianRunner
	env       []string
	sandbox   SandboxConfig
}

func NewRunner(authority *providerrequest.Authority, guardian GuardianRunner, env []string, sandbox SandboxConfig) Runner {
	return Runner{authority: authority, guardian: guardian, env: processguardian.ShellLocaleEnvironment(env), sandbox: sandbox}
}

// ClaimedCommand is constructed by a trusted adapter after it verifies the
// exact tool input, acquires the workspace turn, and claims the call durably.
// Neither the claim nor the execution callbacks come from the provider wire.
type ClaimedCommand struct {
	Identity   providerexecution.RequestIdentity
	Claim      providerrequest.CommandClaim
	Line       string
	Directory  string
	Workspace  string
	Scratch    string
	Home       string
	Timeout    time.Duration
	Ownership  func(context.Context, provider.CommandGuardianOwnership) error
	Quiescence func(context.Context, provider.CommandGuardianQuiescence) error
}

type Outcome struct {
	Output    string
	Notice    string
	Exit      int
	GuardID   string
	Quiescent bool
	Truncated bool

	// SafeToReleaseTurn is guardian evidence, including proof that a launch
	// stopped before acknowledging ownership. Resolved also requires durable
	// closure of the command claim.
	SafeToReleaseTurn bool
	Resolved          bool
}

// Run launches a newly claimed command and closes its exact durable claim.
// The caller must not run a replay or release its workspace turn prematurely.
func (r Runner) Run(ctx context.Context, in ClaimedCommand) (out Outcome, err error) {
	if !in.Claim.Execute || in.Claim.ID == "" || in.Claim.Digest == "" || in.Claim.Ordinal <= 0 {
		return out, fmt.Errorf("command requires a new durable claim")
	}
	if r.authority == nil || r.guardian == nil || in.Ownership == nil || in.Quiescence == nil {
		return out, fmt.Errorf("command requires guardian ownership and quiescence recording")
	}
	if in.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, in.Timeout)
		defer cancel()
	}
	ordinal := int(in.Claim.Ordinal)
	started := time.Now().UTC().Format(time.RFC3339Nano)
	var result processguardian.Result
	var handle processguardian.Handle

	sandbox, launchErr := r.sandbox.Prepare(ctx, in.Workspace, in.Directory, in.Claim, in.Scratch, in.Home)
	if launchErr == nil {
		defer func() { sandbox.Close(result) }()
		payload := command(in.Line, in.Directory, r.env)
		payload.Sandbox = &sandbox.Spec
		handle, launchErr = r.guardian.Start(ctx, payload, func(ctx context.Context, ownership processguardian.Ownership) error {
			return in.Ownership(ctx, provider.CommandGuardianOwnership{
				CommandOrdinal: ordinal,
				StartedAt:      started,
				AcknowledgedAt: time.Now().UTC().Format(time.RFC3339Nano),
				Ownership:      ownership,
			})
		})
	}
	if launchErr == nil {
		out.Output, out.Truncated, result, err = supervise(ctx, handle)
	} else {
		var launch *processguardian.LaunchError
		if errors.As(launchErr, &launch) {
			result = launch.Result
		} else {
			// Setup failures before the guardian acknowledges ownership leave
			// the sandbox payload gated.
			result.Quiescent = true
		}
		err = launchErr
		if result.Quiescent && errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded) {
			err = errors.New(timeoutNotice(in.Timeout))
		}
		if launch == nil || !launch.OwnershipPersisted {
			out.SafeToReleaseTurn = result.Quiescent
			out.Resolved, err = r.abortClaim(in, err)
			return out, err
		}
	}

	out.SafeToReleaseTurn = result.Quiescent
	out.Exit, out.GuardID, out.Quiescent = result.ExitCode, result.GuardID, result.Quiescent
	out.Notice = commandNotice(result, errors.Is(ctx.Err(), context.DeadlineExceeded), in.Timeout, out.Truncated)
	out.Resolved, err = r.completeClaim(in, result, err)
	return out, err
}

func (r Runner) abortClaim(in ClaimedCommand, err error) (bool, error) {
	// An unreleased guard cannot run the payload. Abort still verifies that
	// no guardian row exists in case the ownership write committed ambiguously.
	abortErr := r.authority.AbortCommand(context.Background(), in.Identity, in.Claim.ID, in.Claim.Digest)
	if abortErr != nil {
		return false, errors.Join(err, fmt.Errorf("abort command claim: %w", abortErr))
	}
	return true, err
}

func (r Runner) completeClaim(in ClaimedCommand, result processguardian.Result, err error) (bool, error) {
	if result.GuardID == "" || !result.Quiescent {
		return false, errors.Join(err, fmt.Errorf("command quiescence is unproved"))
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	ingestErr := in.Quiescence(context.Background(), provider.CommandGuardianQuiescence{
		CommandOrdinal: int(in.Claim.Ordinal),
		ExitedAt:       now,
		QuiescentAt:    now,
		Result:         result,
	})
	if ingestErr != nil {
		return false, errors.Join(err, fmt.Errorf("record command quiescence: %w", ingestErr))
	}
	completeErr := r.authority.CompleteCommand(context.Background(), in.Identity, in.Claim.ID, in.Claim.Digest, result.GuardID)
	if completeErr != nil {
		return false, errors.Join(err, fmt.Errorf("complete command claim: %w", completeErr))
	}
	return true, err
}

// commandNotice describes what the agent cannot infer from output alone.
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
