package guardedshell

import (
	"slices"
	"testing"
	"time"

	"kingdom/internal/processguardian"
)

func TestRunnerEnvironmentWithholdsHostCredentialsAndConfiguration(t *testing.T) {
	runner := NewRunner(nil, nil, []string{
		"PATH=/etc/profile", "OPENAI_API_KEY=provider", "OPENCODE_PASSWORD=secret", "KINGDOM_AUTHORITY_TOKEN=token",
		"HOME=/private", "HTTPS_PROXY=host", "LANG=C", "TERM=xterm", "LANGUAGE=en_US", "LC_PAPER=C", "LC_FAKE=omitted",
	}, SandboxConfig{})
	want := []string{"LANG=C", "TERM=xterm", "LANGUAGE=en_US", "LC_PAPER=C"}
	if !slices.Equal(runner.env, want) {
		t.Fatalf("runner environment %v, want %v", runner.env, want)
	}
}

func TestCommandNoticeDoesNotTurnNormalExitIntoTimeout(t *testing.T) {
	finished := processguardian.Result{Quiescent: true}
	if notice := commandNotice(finished, true, time.Second, false); notice != "" {
		t.Fatalf("a finished command was reported as %q", notice)
	}
}

func TestCommandNoticeReportsUnprovedSandboxCompletion(t *testing.T) {
	lost := processguardian.Result{Quiescent: true, Forced: true, FailureCode: "sandbox_completion_unproved", FailureText: "the sandbox ended early"}
	if notice := commandNotice(lost, false, time.Second, false); notice != "Stopped before it finished: the sandbox ended early" {
		t.Fatalf("a lost command was reported as %q", notice)
	}
}
