package processguardian

import "time"

// FailureGuardianLost marks a command whose guardian was lost together with
// Kingdom, so Kingdom stopped the command itself when it started again.
const FailureGuardianLost = "guardian_lost"

// StopOrphanedCommand stops a command whose guardian is gone and returns
// Kingdom's own proof that it stopped, as the runner does when a guardian dies
// under a running Kingdom. A guardian that still runs owns its command and
// leaves its own proof, so its command is left alone and not reported stopped.
// Linux and Windows end a command with its guardian; macOS cannot, so there
// this is what stops it.
func StopOrphanedCommand(ownership Ownership, grace, force time.Duration) (Result, bool, error) {
	if alive, err := ProcessIdentityMatches(ownership.GuardianPID, ownership.GuardianIdentityToken); err != nil || alive {
		return Result{}, false, err
	}
	absent := func() bool {
		return ManagedProcessAbsent(ownership.ChildPID, ownership.TreeID, ownership.ChildIdentityToken, ownership.TreeIdentityToken)
	}
	running := !absent()
	if running {
		if err := terminateAcknowledgedTree(ownership, grace, force); err != nil {
			return Result{}, false, err
		}
		if !absent() {
			return Result{}, false, nil
		}
	}
	result := Result{Ownership: ownership, Forced: running, Quiescent: true, FailureCode: FailureGuardianLost,
		FailureText: "the command's guardian was lost with Kingdom, and the command had already ended"}
	if running {
		result.FailureText = "the command's guardian was lost with Kingdom, so Kingdom stopped the command"
	}
	var err error
	result.EvidenceSHA256, result.EvidenceJSON, err = encodeEvidence(result)
	if err != nil {
		return Result{}, false, err
	}
	return result, true, nil
}
