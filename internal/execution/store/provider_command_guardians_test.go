package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
)

func TestStoreAcknowledgeProviderCommandGuardianFencesActiveLeaseAndReplaysExactly(t *testing.T) {
	t.Parallel()
	s, db, req := providerCommandGuardianFixture(t)
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_fenced", 1)

	stale := ack
	stale.ExpectedLeaseOwner = "stale-worker"
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), stale); err == nil {
		t.Fatal("expected stale lease owner to be fenced")
	} else {
		requireProviderSettlementError(t, err, "acknowledge_provider_process_guard", "lease_lineage_mismatch")
	}
	if count := countPhase2Table(t, db, "provider_process_guards"); count != 0 {
		t.Fatalf("stale acknowledgement persisted %d guards", count)
	}

	first, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack)
	if err != nil || first.Idempotent || first.Guard.Lifecycle != ProviderCommandGuardianLifecycleAcknowledged {
		t.Fatalf("unexpected first acknowledgement: result=%#v err=%v", first, err)
	}
	replay, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack)
	if err != nil || !replay.Idempotent || replay.Guard != first.Guard {
		t.Fatalf("exact acknowledgement replay did not converge: first=%#v replay=%#v err=%v", first, replay, err)
	}

	conflict := ack
	conflict.ChildIdentityToken = "different-child-start"
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), conflict); err == nil {
		t.Fatal("expected changed acknowledgement to conflict")
	} else {
		requireProviderSettlementError(t, err, "acknowledge_provider_process_guard", "guard_conflict")
	}
}

func TestStoreAcknowledgeProviderCommandGuardianConfirmsDurableCommitError(t *testing.T) {
	connector := testutil.NewSQLiteCommitFaultConnector(testdb.DSN(t))
	db := connector.OpenDB()
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	s, db, settlement := providerCommandGuardianFixtureWithDB(t, db)
	ack := providerCommandGuardianAcknowledgement(t, s, settlement, "guard_commit_then_error", 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connector.FailNextDurableCommit(cancel)
	result, err := s.AcknowledgeProviderCommandGuardian(ctx, ack)
	if err != nil {
		t.Fatalf("confirm exact acknowledgement after durable commit error: %v", err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("expected the commit fault to cancel the request before readback")
	}
	if result.Idempotent || result.Guard.Lifecycle != ProviderCommandGuardianLifecycleAcknowledged {
		t.Fatalf("unexpected acknowledged result after commit error: %#v", result)
	}
	normalized, err := normalizeAcknowledgeProviderCommandGuardianRequest(ack)
	if err != nil {
		t.Fatalf("normalize acknowledgement: %v", err)
	}
	if !sameProviderCommandGuardianAcknowledgement(result.Guard, providerCommandGuardianFromAcknowledgement(normalized)) {
		t.Fatalf("readback returned a different acknowledgement lineage: %#v", result.Guard)
	}
	connector.FailNextDurableCommit(nil)
	replay, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack)
	if err != nil || !replay.Idempotent || replay.Guard != result.Guard {
		t.Fatalf("confirm exact acknowledgement replay after durable commit error: replay=%#v err=%v", replay, err)
	}
}

func TestStoreAcknowledgeProviderCommandGuardianRejectsMismatchedDurableCommitReadback(t *testing.T) {
	connector := testutil.NewSQLiteCommitFaultConnector(testdb.DSN(t))
	db := connector.OpenDB()
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	s, db, settlement := providerCommandGuardianFixtureWithDB(t, db)
	ack := providerCommandGuardianAcknowledgement(t, s, settlement, "guard_mismatched_commit", 1)
	if _, err := db.Exec(`CREATE TRIGGER alter_acknowledged_guard_lease AFTER INSERT ON provider_process_guards WHEN NEW.guard_id = 'guard_mismatched_commit' BEGIN UPDATE provider_process_guards SET lease_version = lease_version + 1 WHERE guard_id = NEW.guard_id; END`); err != nil {
		t.Fatalf("create acknowledgement lineage trigger: %v", err)
	}
	connector.FailNextDurableCommit(nil)

	_, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack)
	if err == nil || !errors.Is(err, testutil.ErrDurableCommit) {
		t.Fatalf("expected the mismatched durable row to fail closed with the commit error, got %v", err)
	}
}

func TestStoreProviderCommandGuardianQuiescenceIsIdempotentAndRejectsConflicts(t *testing.T) {
	t.Parallel()
	s, _, req := providerCommandGuardianFixture(t)
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_quiescence", 1)
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack); err != nil {
		t.Fatalf("acknowledge guard: %v", err)
	}
	proof := providerCommandGuardianQuiescenceProof(ack)
	first, err := s.IngestProviderCommandGuardianQuiescence(context.Background(), proof)
	if err != nil || first.Idempotent || first.Guard.Lifecycle != ProviderCommandGuardianLifecycleQuiescent {
		t.Fatalf("unexpected first quiescence proof: result=%#v err=%v", first, err)
	}
	replay, err := s.IngestProviderCommandGuardianQuiescence(context.Background(), proof)
	if err != nil || !replay.Idempotent || replay.Guard != first.Guard {
		t.Fatalf("exact quiescence replay did not converge: first=%#v replay=%#v err=%v", first, replay, err)
	}
	observedAgain := proof
	observedAgain.ExitedAt = "2026-03-01T12:00:05Z"
	observedAgain.QuiescentAt = "2026-03-01T12:00:05Z"
	replay, err = s.IngestProviderCommandGuardianQuiescence(context.Background(), observedAgain)
	if err != nil || !replay.Idempotent || replay.Guard != first.Guard {
		t.Fatalf("quiescence replay with a later observation timestamp did not converge: first=%#v replay=%#v err=%v", first, replay, err)
	}

	conflict := proof
	conflict.TerminationForced = true
	conflict.EvidenceJSON = providerCommandGuardianEvidenceJSON(conflict, true)
	conflict.EvidenceSHA256 = sha256Hex(conflict.EvidenceJSON)
	if _, err := s.IngestProviderCommandGuardianQuiescence(context.Background(), conflict); err == nil {
		t.Fatal("expected changed quiescence proof to conflict")
	} else {
		requireProviderSettlementError(t, err, "ingest_provider_process_guard_quiescence", "quiescence_conflict")
	}

	invalidCapability := proof
	invalidCapability.QuiescenceCapability = "wrong-capability"
	if _, err := s.IngestProviderCommandGuardianQuiescence(context.Background(), invalidCapability); err == nil {
		t.Fatal("expected capability mismatch to be rejected")
	} else {
		requireProviderSettlementError(t, err, "ingest_provider_process_guard_quiescence", "quiescence_capability_mismatch")
	}
}

func TestStoreProviderQuiescenceResumesCancellationPhases(t *testing.T) {
	for _, phase := range []string{"cancellation_requested", "cancellation_dispatched", "stop_retry_requested", "stop_retry_dispatched", "awaiting_quiescence"} {
		for _, replay := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replay=%t", phase, replay), func(t *testing.T) {
				t.Parallel()
				s, db, req := providerCommandGuardianFixture(t)
				ctx := context.Background()
				ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_cancel_phase", 1)
				if _, err := s.AcknowledgeProviderCommandGuardian(ctx, ack); err != nil {
					t.Fatal(err)
				}
				proof := providerCommandGuardianQuiescenceProof(ack)
				if replay {
					if _, err := s.IngestProviderCommandGuardianQuiescence(ctx, proof); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := db.Exec(`UPDATE attempt_executions SET state='committed_cancelled', lease_owner='', lease_expires_at=NULL WHERE attempt_id=?`, ack.AttemptID); err != nil {
					t.Fatal(err)
				}
				if err := s.QueueAttemptCancel(ctx, QueueAttemptCancelRequest{
					CancelOutboxID: "cancel_phase", AttemptID: ack.AttemptID, RunID: ack.RunID, NodeRunID: ack.NodeRunID,
					RequestedAt: proof.QuiescentAt, CreatedAt: proof.QuiescentAt,
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`UPDATE attempt_cancel_outbox SET handoff_state=? WHERE cancel_outbox_id='cancel_phase'`, phase); err != nil {
					t.Fatal(err)
				}
				if _, err := s.IngestProviderCommandGuardianQuiescence(ctx, proof); err != nil {
					t.Fatal(err)
				}
				var got string
				if err := db.QueryRow(`SELECT handoff_state FROM attempt_cancel_outbox WHERE cancel_outbox_id='cancel_phase'`).Scan(&got); err != nil || got != "awaiting_workspace_quiescence" {
					t.Fatalf("quiescent handoff=%q; want retryable workspace handoff: %v", got, err)
				}
				if applied, err := s.RecordAttemptCancelFailure(ctx, RecordAttemptCancelFailureRequest{
					CancelOutboxID: "cancel_phase", ExpectedHandoffState: phase,
					HandoffState: "awaiting_quiescence", LastError: "stop request returned late", UpdatedAt: "2026-03-01T12:00:05Z",
				}); err != nil || applied {
					t.Fatalf("late stop write replaced durable proof promotion: applied=%t err=%v", applied, err)
				}
			})
		}
	}
}

func TestStoreListPendingProviderCommandGuardiansUsesKeyset(t *testing.T) {
	t.Parallel()
	s, _, req := providerCommandGuardianFixture(t)
	firstAck := providerCommandGuardianAcknowledgement(t, s, req, "guard_a", 1)
	secondAck := providerCommandGuardianAcknowledgement(t, s, req, "guard_b", 2)
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), firstAck); err != nil {
		t.Fatalf("acknowledge first guard: %v", err)
	}
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), secondAck); err != nil {
		t.Fatalf("acknowledge second guard: %v", err)
	}
	if _, err := s.IngestProviderCommandGuardianQuiescence(context.Background(), providerCommandGuardianQuiescenceProof(firstAck)); err != nil {
		t.Fatalf("quiesce first guard: %v", err)
	}
	pending, err := s.ListPendingProviderCommandGuardians(context.Background(), "", 1)
	if err != nil || len(pending) != 1 || pending[0].GuardID != firstAck.GuardID {
		t.Fatalf("unexpected pending guard page: guards=%#v err=%v", pending, err)
	}
	last, err := s.ListPendingProviderCommandGuardians(context.Background(), pending[0].GuardID, 1)
	if err != nil || len(last) != 1 || last[0].GuardID != secondAck.GuardID {
		t.Fatalf("unexpected pending guard continuation: guards=%#v err=%v", last, err)
	}
	if _, err := s.ListPendingProviderCommandGuardians(context.Background(), "", 0); err == nil {
		t.Fatal("expected positive pending guard limit")
	}
}

// After only Kingdom was killed, its command bridge cannot complete the claim,
// so recording the guardian's proof does.
func TestStoreGuardianProofCompletesTheCommandsClaim(t *testing.T) {
	t.Parallel()
	s, db, req := providerCommandGuardianFixture(t)
	ctx := context.Background()
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_after_restart", 1)
	if _, err := s.AcknowledgeProviderCommandGuardian(ctx, ack); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestProviderCommandGuardianQuiescence(ctx, providerCommandGuardianQuiescenceProof(ack)); err != nil {
		t.Fatal(err)
	}
	var claimGuard string
	if err := db.QueryRow(`SELECT COALESCE(guard_id, '') FROM provider_command_calls WHERE command_ordinal = 1 AND completed_at IS NOT NULL`).Scan(&claimGuard); err != nil || claimGuard != ack.GuardID {
		t.Fatalf("the command's claim was not completed with its guard: guard=%q err=%v", claimGuard, err)
	}
}

// orphanedGuardProof is Kingdom's own proof for a guard whose guardian was lost.
func orphanedGuardProof(ack AcknowledgeProviderCommandGuardianRequest) CloseOrphanedProviderCommandGuardianRequest {
	proof := providerCommandGuardianQuiescenceProof(ack)
	proof.FailureCode, proof.FailureText = "guardian_lost", "the command's guardian was lost"
	evidence := providerCommandGuardianEvidenceJSON(proof, true)
	return CloseOrphanedProviderCommandGuardianRequest{
		GuardID: ack.GuardID, QuiescentAt: "2026-03-01T12:00:04Z", TerminationForced: true,
		FailureCode: proof.FailureCode, FailureText: proof.FailureText, EvidenceSHA256: sha256Hex(evidence), EvidenceJSON: evidence,
	}
}

func TestStoreClosesOrphanedGuardWithKingdomsProofAndResumesCancellation(t *testing.T) {
	t.Parallel()
	s, db, req := providerCommandGuardianFixture(t)
	ctx := context.Background()
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_orphaned", 1)
	if _, err := s.AcknowledgeProviderCommandGuardian(ctx, ack); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE attempt_executions SET state='committed_cancelled', lease_owner='', lease_expires_at=NULL WHERE attempt_id=?`, ack.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueAttemptCancel(ctx, QueueAttemptCancelRequest{
		CancelOutboxID: "cancel_orphaned", AttemptID: ack.AttemptID, RunID: ack.RunID, NodeRunID: ack.NodeRunID,
		RequestedAt: "2026-03-01T12:00:04Z", CreatedAt: "2026-03-01T12:00:04Z",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE attempt_cancel_outbox SET handoff_state='awaiting_quiescence' WHERE cancel_outbox_id='cancel_orphaned'`); err != nil {
		t.Fatal(err)
	}
	proof := orphanedGuardProof(ack)
	for range 2 {
		if err := s.CloseOrphanedProviderCommandGuardian(ctx, proof); err != nil {
			t.Fatal(err)
		}
	}
	var lifecycle, failureCode, evidence string
	var forced int
	var exitCode sql.NullInt64
	if err := db.QueryRow(`SELECT lifecycle, failure_code, termination_forced, exit_code, quiescence_evidence_json FROM provider_process_guards WHERE guard_id=?`, ack.GuardID).
		Scan(&lifecycle, &failureCode, &forced, &exitCode, &evidence); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "quiescent" || failureCode != "guardian_lost" || forced != 1 || exitCode.Valid || evidence != proof.EvidenceJSON {
		t.Fatalf("closed guard: lifecycle=%q failure=%q forced=%d exit=%#v evidence=%s", lifecycle, failureCode, forced, exitCode, evidence)
	}
	var claimGuard string
	if err := db.QueryRow(`SELECT COALESCE(guard_id, '') FROM provider_command_calls WHERE command_ordinal = 1 AND completed_at IS NOT NULL`).Scan(&claimGuard); err != nil || claimGuard != ack.GuardID {
		t.Fatalf("the command's claim was not completed with its guard: guard=%q err=%v", claimGuard, err)
	}
	var handoffState string
	if err := db.QueryRow(`SELECT handoff_state FROM attempt_cancel_outbox WHERE cancel_outbox_id='cancel_orphaned'`).Scan(&handoffState); err != nil || handoffState != "awaiting_workspace_quiescence" {
		t.Fatalf("the closed guard did not resume its cancellation: state=%q err=%v", handoffState, err)
	}
	// A guardian proof that arrives later does not replace Kingdom's.
	if _, err := s.IngestProviderCommandGuardianQuiescence(ctx, providerCommandGuardianQuiescenceProof(ack)); err == nil {
		t.Fatal("a later guardian proof replaced Kingdom's proof")
	}
}

func TestStoreRefusesOrphanedGuardProofThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	s, db, req := providerCommandGuardianFixture(t)
	ctx := context.Background()
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_orphaned", 1)
	if _, err := s.AcknowledgeProviderCommandGuardian(ctx, ack); err != nil {
		t.Fatal(err)
	}
	other := ack
	other.GuardID, other.ChildPID = "guard_other", ack.ChildPID+1
	wrongGuard := orphanedGuardProof(other)
	wrongGuard.GuardID = ack.GuardID
	wrongDigest := orphanedGuardProof(ack)
	wrongDigest.EvidenceSHA256 = sha256Hex("other")
	beforeAcknowledgement := orphanedGuardProof(ack)
	beforeAcknowledgement.QuiescentAt = "2026-03-01T12:00:01Z"
	for name, proof := range map[string]CloseOrphanedProviderCommandGuardianRequest{
		"another command's evidence": wrongGuard, "a digest of other bytes": wrongDigest, "a stop before the command started": beforeAcknowledgement,
	} {
		if err := s.CloseOrphanedProviderCommandGuardian(ctx, proof); err == nil {
			t.Errorf("%s closed the guard", name)
		}
	}
	var lifecycle string
	if err := db.QueryRow(`SELECT lifecycle FROM provider_process_guards WHERE guard_id=?`, ack.GuardID).Scan(&lifecycle); err != nil || lifecycle != "acknowledged" {
		t.Fatalf("lifecycle=%q err=%v", lifecycle, err)
	}
}

func TestAttemptCommandGuardiansQuiescentRejectsAcknowledgedGuard(t *testing.T) {
	t.Parallel()

	s, _, req := providerCommandGuardianFixture(t)
	ack := providerCommandGuardianAcknowledgement(t, s, req, "guard_acknowledged", 1)
	if _, err := s.AcknowledgeProviderCommandGuardian(context.Background(), ack); err != nil {
		t.Fatalf("acknowledge provider guard: %v", err)
	}

	quiescent, err := s.AttemptCommandGuardiansQuiescent(context.Background(), req.Settlement.AttemptID)
	if err != nil {
		t.Fatalf("check provider guard quiescence: %v", err)
	}
	if quiescent {
		t.Fatal("an acknowledged command guard must block quiescence until the guardian proves it")
	}
}

func providerCommandGuardianFixture(t *testing.T) (*Store, *sql.DB, SettleProviderCompletionAndTerminalRequest) {
	t.Helper()
	return providerCommandGuardianFixtureWithDB(t, testdb.Open(t))
}

func providerCommandGuardianFixtureWithDB(t *testing.T, db *sql.DB) (*Store, *sql.DB, SettleProviderCompletionAndTerminalRequest) {
	t.Helper()
	return unfinishedAtomicProviderSettlementFixtureWithDB(t, db)
}

// providerCommandGuardianAcknowledgement admits the managed commands up to the
// ordinal, as the server does before a command guardian launches one.
func providerCommandGuardianAcknowledgement(t testing.TB, s *Store, req SettleProviderCompletionAndTerminalRequest, guardID string, commandOrdinal int64) AcknowledgeProviderCommandGuardianRequest {
	t.Helper()
	claimBoundCommands(t, s, req.Settlement.ProviderInvocationID, commandOrdinal)
	return AcknowledgeProviderCommandGuardianRequest{
		GuardID:               guardID,
		ProviderInvocationID:  req.Settlement.ProviderInvocationID,
		AttemptID:             req.Settlement.AttemptID,
		RunID:                 req.Settlement.RunID,
		NodeRunID:             req.Settlement.NodeRunID,
		CommandOrdinal:        commandOrdinal,
		Platform:              "unix_process_group",
		GuardianPID:           2001 + commandOrdinal,
		GuardianIdentityToken: fmt.Sprintf("guardian-%d", commandOrdinal),
		ChildPID:              3001 + commandOrdinal,
		ChildIdentityToken:    fmt.Sprintf("child-%d", commandOrdinal),
		TreeID:                fmt.Sprintf("%d", 3001+commandOrdinal),
		TreeIdentityToken:     fmt.Sprintf("tree-%d", commandOrdinal),
		QuiescenceCapability:  "capability-" + guardID,
		ExpectedLeaseOwner:    req.ExpectedLeaseOwner,
		ExpectedLeaseVersion:  req.ExpectedLeaseVersion,
		StartedAt:             "2026-03-01T12:00:02Z",
		AcknowledgedAt:        "2026-03-01T12:00:03Z",
	}
}

func providerCommandGuardianQuiescenceProof(ack AcknowledgeProviderCommandGuardianRequest) IngestProviderCommandGuardianQuiescenceRequest {
	proof := IngestProviderCommandGuardianQuiescenceRequest{
		GuardID:               ack.GuardID,
		ProviderInvocationID:  ack.ProviderInvocationID,
		AttemptID:             ack.AttemptID,
		RunID:                 ack.RunID,
		NodeRunID:             ack.NodeRunID,
		Platform:              ack.Platform,
		GuardianPID:           ack.GuardianPID,
		GuardianIdentityToken: ack.GuardianIdentityToken,
		ChildPID:              ack.ChildPID,
		ChildIdentityToken:    ack.ChildIdentityToken,
		TreeID:                ack.TreeID,
		TreeIdentityToken:     ack.TreeIdentityToken,
		QuiescenceCapability:  ack.QuiescenceCapability,
		ExitedAt:              "2026-03-01T12:00:04Z",
		QuiescentAt:           "2026-03-01T12:00:04Z",
		EvidenceJSON:          "",
	}
	proof.EvidenceJSON = providerCommandGuardianEvidenceJSON(proof, false)
	proof.EvidenceSHA256 = sha256Hex(proof.EvidenceJSON)
	return proof
}

func providerCommandGuardianEvidenceJSON(proof IngestProviderCommandGuardianQuiescenceRequest, forced bool) string {
	return fmt.Sprintf(`{"type":"result","result":{"GuardID":%q,"ChildPID":%d,"TreeID":%s,"Platform":%q,"Quiescent":true,"ExitCode":%d,"ExitSignal":%d,"Forced":%t,"FailureCode":%q,"FailureText":%q}}`, proof.GuardID, proof.ChildPID, proof.TreeID, proof.Platform, proof.ExitCode, proof.ExitSignal, forced, proof.FailureCode, proof.FailureText)
}
