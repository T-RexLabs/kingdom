package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/netaccess"
	"kingdom/internal/processguardian"
)

func newTestBridge(t *testing.T, bound *boundRun) (*commandBridge, *[]int) {
	t.Helper()
	runtimeRoot := t.TempDir()
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: runtimeRoot, CancelGrace: 100 * time.Millisecond, CancelForce: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := processguardian.CreateShellScratch(runtimeRoot, bound.identity.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = processguardian.ReleaseShellScratch(context.Background(), runtimeRoot, bound.identity.ProfileID)
	})
	bridge := newCommandBridge(bound.authority, testCommandGuardian{t, runner}, os.Environ(), commandSandboxConfig{runtimeRoot: runtimeRoot})
	req := ExecuteRequest{}
	ordinals := bound.guardianRecorder(&req, bound.attempt, bound.invoke)
	if err := bridge.register(bound.identity, &commandRegistration{workspace: bound.workspace, scratch: scratch, home: t.TempDir(), ownership: req.OnCommandGuardianOwnership, quiescence: req.OnCommandGuardianQuiescence}); err != nil {
		t.Fatal(err)
	}
	return bridge, ordinals
}

// These bridge tests exercise request claims and real guardian lifecycle on
// the development host. Native containment has platform-specific fixtures.
type testCommandGuardian struct {
	t      *testing.T
	runner *processguardian.Runner
}

func (g testCommandGuardian) Start(ctx context.Context, command processguardian.Command, persist processguardian.PersistOwnership) (processguardian.Handle, error) {
	g.t.Helper()
	if command.Sandbox == nil {
		g.t.Error("managed shell command reached the guardian without a sandbox specification")
	}
	command.Sandbox = nil
	return g.runner.Start(ctx, command, persist)
}

func shellCall(bound *boundRun, callID, command string) commandInput {
	return shellCallWithTimeout(bound, callID, command, 20000)
}

func shellCallWithTimeout(bound *boundRun, callID, command string, timeout int64) commandInput {
	input, _ := json.Marshal(map[string]any{"command": command, "timeout": timeout})
	return commandInput{Identity: bound.identity, MessageID: "msg_assistant", CallID: callID, Command: command, Cwd: bound.workspace, ToolInput: input}
}

func TestCommandRunsGuardedAndIsClaimedOnce(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, ordinals := newTestBridge(t, bound)
	call := shellCall(bound, "call-1", "echo ran >> runs.txt; echo output")
	first, err := bridge.invoke(context.Background(), call)
	if err != nil || strings.TrimSpace(first.Output) != "output" || first.Exit != 0 || !first.Quiescent || first.GuardID == "" {
		t.Fatalf("result %#v error %v", first, err)
	}
	replay, err := bridge.invoke(context.Background(), call)
	if err != nil || replay != first {
		t.Fatalf("replay %#v error %v", replay, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(bound.workspace, "runs.txt")); string(raw) != "ran\n" {
		t.Fatalf("a replayed tool call ran the command again: %q", raw)
	}
	if len(*ordinals) != 1 {
		t.Fatalf("guardian ordinals %v", *ordinals)
	}
	var completed int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls WHERE guard_id=? AND completed_at IS NOT NULL`, first.GuardID).Scan(&completed); err != nil || completed != 1 {
		t.Fatalf("claim completion %d %v", completed, err)
	}
}

func TestCommandRunsInItsRequestedWorkspaceDirectory(t *testing.T) {
	t.Parallel()
	for _, spelling := range []string{"relative", "absolute", "symlink"} {
		t.Run(spelling, func(t *testing.T) {
			bound := newBoundRun(t)
			bridge, _ := newTestBridge(t, bound)
			directory := filepath.Join(bound.workspace, "packages", "app")
			if err := os.MkdirAll(directory, 0o700); err != nil {
				t.Fatal(err)
			}
			workdir := "packages/app"
			if spelling == "absolute" {
				workdir = directory
			}
			if spelling == "symlink" {
				workdir = "app-link"
				if err := os.Symlink(directory, filepath.Join(bound.workspace, workdir)); err != nil {
					t.Fatal(err)
				}
			}
			call := shellCall(bound, "call-nested", "pwd; echo ran >> runs.txt")
			call.Cwd = directory
			call.ToolInput, _ = json.Marshal(map[string]any{"command": call.Command, "timeout": 20000, "workdir": workdir})
			result, err := bridge.invoke(context.Background(), call)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := filepath.EvalSymlinks(directory)
			if err != nil || strings.TrimSpace(result.Output) != canonical {
				t.Fatalf("cwd=%q want=%q err=%v", result.Output, canonical, err)
			}
			if _, err := bridge.invoke(context.Background(), call); err != nil {
				t.Fatal(err)
			}
			if raw, err := os.ReadFile(filepath.Join(directory, "runs.txt")); err != nil || string(raw) != "ran\n" {
				t.Fatalf("nested command replay: %q %v", raw, err)
			}
			if _, err := os.Stat(filepath.Join(bound.workspace, "runs.txt")); !os.IsNotExist(err) {
				t.Fatalf("command ran in root: %v", err)
			}
		})
	}
}

func TestCommandRejectsInvalidWorkspaceDirectoriesBeforeClaiming(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(bound.workspace, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bound.workspace, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, workdir := range []string{"missing", "file", "escape", "..", external} {
		t.Run(workdir, func(t *testing.T) {
			call := shellCall(bound, "call-invalid", "true")
			call.Cwd = filepath.Join(bound.workspace, workdir)
			if filepath.IsAbs(workdir) {
				call.Cwd = workdir
			}
			call.ToolInput, _ = json.Marshal(map[string]any{"command": call.Command, "timeout": 20000, "workdir": workdir})
			if _, err := bridge.invoke(context.Background(), call); err == nil {
				t.Fatal("invalid directory accepted")
			}
		})
	}
	var claims int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("refused directories left claims: %d %v", claims, err)
	}
}

func TestCommandKeepsExitStatusAndBoundsOutput(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	result, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "head -c 200000 /dev/zero | tr '\\000' x; exit 3"))
	if err != nil || result.Exit != 3 || !result.Truncated || len(result.Output) != commandOutputLimit {
		t.Fatalf("exit=%d truncated=%v output=%d error=%v", result.Exit, result.Truncated, len(result.Output), err)
	}
}

// A shell call is activity from the moment it arrives, so a command waiting
// for its turn is not silence either.
func TestShellCallIsActivityWhileItHoldsItsTurn(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	if _, _, ok := bridge.shellActivity(bound.identity); ok {
		t.Fatal("a request that never ran a command reported shell activity")
	}
	registration := bridge.registration(bound.identity)
	if err := registration.turns.take(context.Background(), fileTools); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "sleep 1"))
		finished <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if _, _, ok := bridge.shellActivity(bound.identity); ok {
		t.Fatal("a shell call waiting behind a file tool counted as activity")
	}
	registration.turns.leave()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if busy, _, _ := bridge.shellActivity(bound.identity); busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a running shell call is not activity")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	busy, sinceReturn, ok := bridge.shellActivity(bound.identity)
	if !ok || busy || sinceReturn > 5*time.Second {
		t.Fatalf("after its return: busy=%v since=%v ok=%v", busy, sinceReturn, ok)
	}
	if _, err := bridge.invoke(context.Background(), shellCall(bound, "call-2", "")); err == nil {
		t.Fatal("an empty command was accepted")
	}
	if busy, _, _ := bridge.shellActivity(bound.identity); busy {
		t.Fatal("a refused shell call stayed in progress")
	}
}

// The plugin states the limits to the agent; they must be the ones Kingdom
// enforces.
func TestShellToolTextStatesTheEnforcedLimits(t *testing.T) {
	t.Parallel()
	source, err := pluginSource.ReadFile("plugin/index.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("default is %d minutes", int(defaultCommandTimeout.Minutes())),
		fmt.Sprintf("up to %d hours", int(maxCommandTimeout.Hours())),
		fmt.Sprintf("Defaults to %d (%d minutes)", defaultCommandTimeout.Milliseconds(), int(defaultCommandTimeout.Minutes())),
		fmt.Sprintf("at most %d (%d hours)", maxCommandTimeout.Milliseconds(), int(maxCommandTimeout.Hours())),
		fmt.Sprintf("cut off after %d KB", commandOutputLimit>>10),
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("the shell tool text does not state %q", want)
		}
	}
}

func TestCommandTimeoutIsTheDefaultOrTheRequestUpToTheMaximum(t *testing.T) {
	t.Parallel()
	millis := func(value int64) *int64 { return &value }
	for _, tc := range []struct {
		name      string
		requested *int64
		want      time.Duration
		refused   bool
	}{
		{name: "absent", want: defaultCommandTimeout},
		{name: "one millisecond", requested: millis(1), want: time.Millisecond},
		{name: "ten minutes", requested: millis(600_000), want: 10 * time.Minute},
		{name: "the maximum", requested: millis(maxCommandTimeout.Milliseconds()), want: maxCommandTimeout},
		{name: "above the maximum", requested: millis(1 << 62), want: maxCommandTimeout},
		{name: "zero", requested: millis(0), refused: true},
		{name: "negative", requested: millis(-1), refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := commandTimeout(tc.requested)
			if tc.refused != (err != nil) || got != tc.want {
				t.Fatalf("timeout %v error %v", got, err)
			}
		})
	}
}

func TestCommandTellsTheAgentHowItEnded(t *testing.T) {
	t.Parallel()
	cut := "The output was too long and was cut off."
	for _, tc := range []struct {
		name, command string
		timeout       int64
		notice        string
	}{
		{name: "success", command: "echo started", timeout: 20000},
		{name: "exit code", command: "echo started; exit 3", timeout: 20000, notice: "Exited with code 3."},
		{name: "signal", command: "echo started; kill -9 $$", timeout: 20000, notice: "Killed by signal 9."},
		{name: "timeout", command: "echo started; sleep 60", timeout: 1500, notice: "Timed out after 1.5 s and was stopped. The output may be incomplete. Use a larger timeout if the command needs more time."},
		{name: "leftover process", command: "echo started; sleep 60 &", timeout: 20000, notice: "Exited with code 0. Processes it left running were stopped."},
		{name: "leftover process after a failure", command: "echo started; sleep 60 & exit 3", timeout: 20000, notice: "Exited with code 3. Processes it left running were stopped."},
		{name: "long output", command: "echo started; head -c 200000 /dev/zero", timeout: 20000, notice: cut},
		{name: "long output of a failure", command: "echo started; head -c 200000 /dev/zero; exit 3", timeout: 20000, notice: "Exited with code 3. " + cut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bound := newBoundRun(t)
			bridge, _ := newTestBridge(t, bound)
			result, err := bridge.invoke(context.Background(), shellCallWithTimeout(bound, "call-1", tc.command, tc.timeout))
			if err != nil || !result.Quiescent || !strings.HasPrefix(result.Output, "started\n") {
				t.Fatalf("result %#v error %v", result, err)
			}
			if result.Notice != tc.notice {
				t.Fatalf("notice %q, want %q", result.Notice, tc.notice)
			}
			next, err := bridge.invoke(context.Background(), shellCall(bound, "call-2", "echo next"))
			if err != nil || next.Output != "next\n" || next.Notice != "" {
				t.Fatalf("the next command: %#v error %v", next, err)
			}
		})
	}
}

// A command whose time runs out while it starts may or may not have run, so the
// agent is told about the timeout and not about Kingdom's launch steps.
func TestCommandTimeoutWhileStartingIsReportedAsATimeout(t *testing.T) {
	t.Parallel()
	for _, persisted := range []bool{false, true} {
		t.Run(fmt.Sprintf("guardian persisted=%t", persisted), func(t *testing.T) {
			t.Parallel()
			bound := newBoundRun(t)
			bridge, _ := newTestBridge(t, bound)
			registration := bridge.registrations[bound.identity]
			record := registration.ownership
			registration.ownership = func(ctx context.Context, ownership CommandGuardianOwnership) error {
				if persisted {
					if err := record(ctx, ownership); err != nil {
						return err
					}
				}
				<-ctx.Done()
				if persisted {
					return nil
				}
				return ctx.Err()
			}
			_, err := bridge.invoke(context.Background(), shellCallWithTimeout(bound, "call-1", "echo started", 1500))
			if err == nil || err.Error() != timeoutNotice(1500*time.Millisecond) {
				t.Fatalf("the agent was told %v", err)
			}
			registration.ownership = record
			if next, err := bridge.invoke(context.Background(), shellCall(bound, "call-2", "echo next")); err != nil || next.Output != "next\n" {
				t.Fatalf("the next command: %#v error %v", next, err)
			}
			if err := bridge.cancel(context.Background(), bound.identity); err != nil {
				t.Fatal(err)
			}
			if err := providerrequest.RequireResourcesClosedTx(context.Background(), bound.db, "binding-"+bound.invoke); err != nil {
				t.Fatalf("the stopped command stayed open: %v", err)
			}
		})
	}
}

// The time limit can run out while a cancellation or a normal end is already
// decided, so only the guardian's own report makes it a timeout.
func TestCommandNoticeFollowsTheGuardiansReport(t *testing.T) {
	t.Parallel()
	finished := processguardian.Result{Quiescent: true}
	if notice := commandNotice(finished, true, time.Second, false); notice != "" {
		t.Fatalf("a finished command was reported as %q", notice)
	}
	lost := processguardian.Result{Quiescent: true, Forced: true, FailureCode: "sandbox_completion_unproved", FailureText: "the sandbox ended early"}
	if notice := commandNotice(lost, false, time.Second, false); notice != "Stopped before it finished: the sandbox ended early" {
		t.Fatalf("a lost command was reported as %q", notice)
	}
}

func TestCommandIsRefusedBeforeAnyClaimWhenItIsNotTheToolCall(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	elsewhere := shellCall(bound, "call-1", "true")
	elsewhere.Cwd = filepath.Dir(bound.workspace)
	background := shellCall(bound, "call-2", "true")
	background.ToolInput = json.RawMessage(`{"command":"true","timeout":20000,"background":true}`)
	different := shellCall(bound, "call-3", "true")
	different.ToolInput = json.RawMessage(`{"command":"false","timeout":20000}`)
	zero := shellCall(bound, "call-4", "true")
	zero.ToolInput = json.RawMessage(`{"command":"true","timeout":0}`)
	foreign := shellCall(bound, "call-5", "true")
	foreign.Identity.RequestID = "msg_other"
	if err := os.Mkdir(filepath.Join(bound.workspace, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	differentDirectory := shellCall(bound, "call-6", "true")
	differentDirectory.Cwd = filepath.Join(bound.workspace, "nested")
	for name, call := range map[string]commandInput{"cwd": elsewhere, "background": background, "other command": different, "zero timeout": zero, "unregistered": foreign, "other directory": differentDirectory} {
		t.Run(name, func(t *testing.T) {
			if _, err := bridge.invoke(context.Background(), call); err == nil {
				t.Fatal("accepted a command that is not its tool call")
			}
		})
	}
	var claims int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("refused commands left claims: %d %v", claims, err)
	}
}

func TestCommandCannotStartAfterAdmissionCloses(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	if err := bridge.cancel(context.Background(), bound.identity); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "touch late.txt")); err == nil {
		t.Fatal("a command started after cancellation")
	}
	if _, err := os.Stat(filepath.Join(bound.workspace, "late.txt")); err == nil {
		t.Fatal("a refused command had an effect")
	}
}

func TestCommandCancellationStopsTheTreeAndClosesTheClaim(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	finished := make(chan error, 1)
	go func() {
		_, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "sleep 30; touch survived.txt"))
		finished <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var claims int
		if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil {
			t.Fatal(err)
		}
		if claims == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command was never claimed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := bridge.cancel(context.Background(), bound.identity); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the invoking call never returned")
	}
	var open int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls WHERE completed_at IS NULL AND aborted_at IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("cancelled command left an unresolved claim: %d %v", open, err)
	}
	if _, err := os.Stat(filepath.Join(bound.workspace, "survived.txt")); err == nil {
		t.Fatal("the command continued after cancellation")
	}
}

func TestCommandWithUnknownOutcomeAfterRestartIsNotRunAgain(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	call := shellCall(bound, "call-1", "echo ran >> runs.txt")
	first, _ := newTestBridge(t, bound)
	if _, err := first.invoke(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	restarted, _ := newTestBridge(t, bound)
	if _, err := restarted.invoke(context.Background(), call); err == nil {
		t.Fatal("a command from before a restart returned a result or ran again")
	}
	if raw, _ := os.ReadFile(filepath.Join(bound.workspace, "runs.txt")); string(raw) != "ran\n" {
		t.Fatalf("command ran again after restart: %q", raw)
	}
}

func TestCommandEnvironmentWithholdsHostCredentialsAndConfiguration(t *testing.T) {
	t.Parallel()
	bridge := newCommandBridge(nil, nil, []string{
		"PATH=/etc/profile", "OPENAI_API_KEY=provider", "OPENCODE_PASSWORD=secret", "KINGDOM_AUTHORITY_TOKEN=token",
		"HOME=/private", "HTTPS_PROXY=host", "LANG=C", "TERM=xterm", "LANGUAGE=en_US", "LC_PAPER=C", "LC_FAKE=omitted",
	}, commandSandboxConfig{})
	want := []string{"LANG=C", "TERM=xterm", "LANGUAGE=en_US", "LC_PAPER=C"}
	if !slices.Equal(bridge.env, want) {
		t.Fatalf("bridge environment %v, want %v", bridge.env, want)
	}
}

// It replaces the default logger, so it doesn't run in parallel.
func TestCommandRefusedAtGuardianAdmissionNeverRanAndClosesItsClaim(t *testing.T) {
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	// Cancellation closes admission in the database before the guardian's
	// ownership is acknowledged, so the acknowledgement is refused.
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	bridge.registrations[bound.identity].ownership = func(ctx context.Context, _ CommandGuardianOwnership) error {
		if err := bound.authority.CloseAdmission(ctx, bound.identity); err != nil {
			return err
		}
		// What recording ownership answers once admission is closed.
		return fmt.Errorf("record command ownership: %w", providerrequest.ErrAdmissionClosed)
	}
	if _, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "touch ran.txt")); !errors.Is(err, providerrequest.ErrAdmissionClosed) {
		t.Fatalf("a refused command reported %v", err)
	}
	// A request that stops or ends refuses its commands; that is no failure.
	if logged.Len() != 0 {
		t.Fatalf("a refused command was logged: %q", logged.String())
	}
	if _, err := os.Stat(filepath.Join(bound.workspace, "ran.txt")); err == nil {
		t.Fatal("a command ran although its guardian was refused")
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), bound.db, "binding-"+bound.invoke); err != nil {
		t.Fatalf("the unlaunched claim stayed open: %v", err)
	}
}

type failingGuardian struct{ err error }

func (g failingGuardian) Start(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
	return nil, g.err
}

// A command Kingdom can't set up fails as the tool call, whose error the
// activity shows, and is logged as Kingdom's own failure. It replaces the
// default logger, so it doesn't run in parallel.
func TestCommandKingdomCouldNotStartIsLogged(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	bridge.runner = failingGuardian{fmt.Errorf("sandbox specification is invalid")}
	if _, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "true")); err == nil || err.Error() != "sandbox specification is invalid" {
		t.Fatalf("the agent was told %v", err)
	}
	if line := logged.String(); !strings.Contains(line, `msg="shell command could not start" call=call-1 error="sandbox specification is invalid"`) {
		t.Fatalf("log = %q", line)
	}
}

// A command waits while its folder's dependencies are installed, and the
// install waits for running commands.
func TestCommandWaitsWhileItsFolderIsHeld(t *testing.T) {
	t.Parallel()
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	release, err := bridge.gates.Hold(t.Context(), bound.workspace)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan commandResult, 1)
	go func() {
		result, err := bridge.invoke(context.Background(), shellCall(bound, "call-1", "echo ran"))
		if err != nil {
			t.Error(err)
		}
		done <- result
	}()
	select {
	case <-done:
		t.Fatal("a command ran while its folder was held")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if result := <-done; strings.TrimSpace(result.Output) != "ran" {
		t.Fatalf("result %#v", result)
	}
	// Once the command is proven stopped, the folder can be held again.
	again, err := bridge.gates.Hold(t.Context(), bound.workspace)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func TestNetworkNoticeStatesEachRefusalOnce(t *testing.T) {
	if got := networkNotice(nil); got != "" {
		t.Fatalf("a command without refusals got %q", got)
	}
	visits := []netaccess.Visit{
		{Host: "registry.npmjs.org", Port: 443, Outcome: netaccess.Reached, Requests: 3},
		{Host: "api.example.com", Port: 443, Outcome: netaccess.Refused, Reason: "it isn't in Allowed Hosts, and this run's Internet Access is Limited", Requests: 2},
	}
	want := "Kingdom refused api.example.com:443: it isn't in Allowed Hosts, and this run's Internet Access is Limited."
	if got := networkNotice(visits); got != want {
		t.Fatalf("networkNotice = %q, want %q", got, want)
	}
	var many []netaccess.Visit
	for i := range 8 {
		many = append(many, netaccess.Visit{Host: fmt.Sprintf("host%d.example", i), Port: 443, Outcome: netaccess.Refused, Reason: "no"})
	}
	if got := networkNotice(many); strings.Count(got, "Kingdom refused host") != 5 || !strings.HasSuffix(got, "Kingdom refused 3 more hosts.") {
		t.Fatalf("many refusals = %q", got)
	}
}
