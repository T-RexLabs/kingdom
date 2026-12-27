package orchestration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/processguardian"
	"kingdom/internal/providers/provider"
)

func TestCommandGuardianEvidenceUsesPersistedOwner(t *testing.T) {
	for _, engine := range []string{"opencode", "rexy"} {
		t.Run(engine, func(t *testing.T) {
			h := newOwnedTerminalHandoffHarness(t, engine)
			h.addPendingGuardEvidence(t, 1)
			wrongRoot := t.TempDir()
			h.loop.guardianRuntimeRoot = h.runtimeDir
			h.loop.rexyGuardianRuntimeRoot = wrongRoot
			if engine == "rexy" {
				h.loop.guardianRuntimeRoot = wrongRoot
				h.loop.rexyGuardianRuntimeRoot = h.runtimeDir
			}

			const guardID = "guard_terminal_handoff_001"
			correctPath := providerGuardEvidencePath(h.runtimeDir, guardID)
			evidence, err := os.ReadFile(correctPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(wrongRoot+"/provider-process-guards/quiescence", 0o700); err != nil {
				t.Fatal(err)
			}
			wrongPath := providerGuardEvidencePath(wrongRoot, guardID)
			if err := os.WriteFile(wrongPath, evidence, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(correctPath); err != nil {
				t.Fatal(err)
			}

			if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(t.Context(), "", 10, false); err != nil {
				t.Fatal(err)
			}
			pending, err := h.store.ListPendingProviderCommandGuardians(t.Context(), "", 10)
			if err != nil || len(pending) != 1 || pending[0].GuardID != guardID || pending[0].BackendEngine != engine {
				t.Fatalf("expected proof to remain pending for %s; got %#v (%v)", engine, pending, err)
			}

			if err := os.WriteFile(correctPath, evidence, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(t.Context(), "", 10, true); err != nil {
				t.Fatal(err)
			}
			pending, err = h.store.ListPendingProviderCommandGuardians(t.Context(), "", 10)
			if err != nil || len(pending) != 0 {
				t.Fatalf("owning root did not settle proof: %#v (%v)", pending, err)
			}
			if _, err := os.Stat(correctPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("owning root evidence was not cleaned: %v", err)
			}
			if _, _, _, err := processguardian.ReadQuiescenceEvidence(wrongRoot, guardID); err != nil {
				t.Fatalf("non-owning root evidence was modified: %v", err)
			}
		})
	}
}

func TestCommandGuardianCallbackCleansEvidenceUsingPersistedOwner(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	h.loop.rexyGuardianRuntimeRoot = h.runtimeDir
	h.loop.guardianRuntimeRoot = t.TempDir()
	invocation := h.addInvocation(t, 1)
	h.endCommand(t, invocation, 1, processguardian.Result{})
	const guardID = "guard_terminal_handoff_001"
	result, digest, evidence, err := processguardian.ReadQuiescenceEvidence(h.runtimeDir, guardID)
	if err != nil {
		t.Fatal(err)
	}
	result.EvidenceSHA256 = digest
	result.EvidenceJSON = evidence
	wrongPath := providerGuardEvidencePath(h.loop.guardianRuntimeRoot, guardID)
	if err := os.MkdirAll(filepath.Dir(wrongPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrongPath, []byte(evidence), 0o600); err != nil {
		t.Fatal(err)
	}

	job := h.baseHandoffJob(invocation, 1)
	job.run.BackendEngine = "opencode"
	err = h.loop.ingestProviderCommandGuardianQuiescence(t.Context(), job, provider.CommandGuardianQuiescence{
		ExitedAt:    "2026-03-01T12:00:04Z",
		QuiescentAt: "2026-03-01T12:00:04Z",
		Result:      result,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(providerGuardEvidencePath(h.runtimeDir, guardID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("owning root evidence was not cleaned: %v", err)
	}
	if _, _, _, err := processguardian.ReadQuiescenceEvidence(h.loop.guardianRuntimeRoot, guardID); err != nil {
		t.Fatalf("non-owning root evidence was modified: %v", err)
	}
}
