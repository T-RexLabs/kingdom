package opencode

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
)

func TestSandboxPreflightRefusesShellCapableRequestBeforeProviderStartup(t *testing.T) {
	t.Parallel()
	unavailable := errors.New("native shell sandbox unavailable")
	service := &Service{
		requests: &requestRuntime{authority: providerrequest.NewAuthority(nil, nil)},
		probeShell: func(_ context.Context, proxy bool) error {
			if proxy {
				t.Fatal("offline request required a proxy")
			}
			return unavailable
		},
	}
	_, err := service.Prepare(context.Background(), ExecuteRequest{
		AttemptID: "attempt", InvocationID: "invocation", RunID: "run", Agent: "builder",
		System: "build", WorkspacePath: t.TempDir(),
	})
	if !errors.Is(err, unavailable) {
		t.Fatalf("expected native probe failure, got %v", err)
	}
	preflight, ok := errors.AsType[*providerrequest.SandboxPreflightError](err)
	if !ok || preflight.OperatorMessage == "" {
		t.Fatalf("expected an operator-facing sandbox explanation, got %v", err)
	}
}

func TestSandboxPreflightMessageExplainsNativeFailureWithoutRawDiagnostics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ platform, cause, want string }{
		{"darwin", "process tracking was not verified: private_path", "find and stop every process"},
		{"darwin", "process tracking was not verified: processes kept exiting: private_path", "too busy"},
		{"darwin", "verify Seatbelt command broker: broker connection: private_path", "could not reach the local HTTPS broker"},
		{"linux", "bwrap: setting up uid map: Permission denied: private_path", "permits unprivileged user namespaces"},
		{"windows", "Windows ProcessContainer could not reach the packaged Kingdom HTTPS broker. Check the installed package and run InstallSandboxFirewall.ps1: private_path", "Run InstallSandboxFirewall.ps1"},
	} {
		message := sandboxPreflightMessage(tc.platform, true, errors.New(tc.cause))
		if !strings.Contains(message, tc.want) || strings.Contains(message, "private_path") {
			t.Errorf("sandbox message for %s = %q, want %q without raw detail", tc.platform, message, tc.want)
		}
	}
}

func TestSandboxPreflightDoesNotApplyToPlanning(t *testing.T) {
	t.Parallel()
	service := &Service{
		closed: true,
		probeShell: func(context.Context, bool) error {
			t.Fatal("read-only planning reached the shell probe")
			return nil
		},
	}
	_, err := service.Prepare(t.Context(), ExecuteRequest{
		AttemptID: "operation", InvocationID: "invocation", Agent: "plan-author",
		System: "plan", WorkspacePath: t.TempDir(),
	})
	if err == nil || err.Error() != "OpenCode service is closed" {
		t.Fatalf("planning did not proceed to service readiness: %v", err)
	}
}

func TestSandboxPreflightUsesApprovedDestinationsForCanonicalNode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		class    string
		wantMode bool
	}{
		{name: "offline class", class: workflow.NodeClassValidationGates},
		{name: "brokered class", class: workflow.NodeClassDelegatedExecution, wantMode: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newOwnerFixture(t, t.TempDir())
			fixture.runOwner("attempt", "invocation")
			fixture.exec(`UPDATE attempt_executions SET state='queued',active_provider_invocation_id=NULL WHERE attempt_id='attempt'`)
			fixture.exec(`DELETE FROM provider_invocations WHERE provider_invocation_id='invocation'`)
			fixture.exec(`INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('correct','workflow','build-attempt','role',?,?)`, tc.class, fixture.now.Format(time.RFC3339Nano))
			policy, err := policyguard.NewGuard(policyguard.NetworkPolicy{
				Mode: "deny_by_default",
				Roles: map[string]policyguard.NetworkRoleRule{
					"role": {NodeClassOverrides: map[string][]string{workflow.NodeClassDelegatedExecution: {"registry.example"}}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			probeErr := errors.New("fixture capability probe returned")
			service := &Service{
				requests: &requestRuntime{authority: providerrequest.NewAuthority(fixture.db, nil).WithCommandNetworkPolicy(policy)},
				probeShell: func(_ context.Context, proxy bool) error {
					if proxy != tc.wantMode {
						t.Errorf("network probe mode = %t, want %t", proxy, tc.wantMode)
					}
					return probeErr
				},
			}
			_, err = service.Prepare(t.Context(), ExecuteRequest{
				AttemptID: "attempt", InvocationID: "invocation", RunID: "run", Agent: "builder",
				System: "build", WorkspacePath: fixture.workspace,
			})
			if !errors.Is(err, probeErr) {
				t.Fatalf("returned %v before native preflight", err)
			}
		})
	}
}

func TestShellSandboxProtectsNestedRuntimePathsAndUsesTheRequestScratch(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nestedGit := filepath.Join(workspace, "nested", ".git")
	if err := os.MkdirAll(nestedGit, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := commandSandboxConfig{runtimeRoot: t.TempDir()}
	scratch, err := processguardian.CreateShellScratch(cfg.runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	sandbox, err := cfg.prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sandbox.spec.ProtectedPaths, filepath.Join(workspace, ".kingdom")) {
		t.Fatalf("missing reserved paths: %v", sandbox.spec.ProtectedPaths)
	}
	if runtime.GOOS == "linux" {
		if !slices.Contains(sandbox.spec.ReservedNames, ".git") || slices.Contains(sandbox.spec.ProtectedPaths, nestedGit) {
			t.Fatalf("Linux guardian must discover nested reserved paths: %+v", sandbox.spec)
		}
	} else if !slices.Contains(sandbox.spec.ProtectedPaths, nestedGit) {
		t.Fatalf("missing nested reserved path: %v", sandbox.spec.ProtectedPaths)
	}
	if sandbox.spec.ScratchDir != scratch || sandbox.spec.HomeDir != home || !sandbox.spec.TrackScratch || sandbox.spec.ProxyURL != "" {
		t.Fatalf("unexpected scratch or proxy configuration: %+v", sandbox.spec)
	}
	if _, err := cfg.prepare(context.Background(), workspace, nestedGit, providerrequest.CommandClaim{}, scratch, home); err == nil {
		t.Fatal("admitted a working directory inside protected Git state")
	}
	if _, err := cfg.prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, filepath.Join(workspace, "nested"), home); err == nil {
		t.Fatal("admitted a scratch directory inside the workspace")
	}
	if _, err := cfg.prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, filepath.Join(workspace, "nested")); err == nil {
		t.Fatal("admitted a home directory inside the workspace")
	}
	sandbox.close(processguardian.Result{Quiescent: true})
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("a finished command removed its request's scratch: %v", err)
	}
	if err := processguardian.ReleaseShellScratch(context.Background(), cfg.runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("request scratch stayed after its release: %v", err)
	}
}

// A networked command's broker port stays reserved until the command is proven
// stopped, and is released then.
func TestShellSandboxReleasesBrokerPortWhenCommandStops(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("the broker port is reserved only where the shell reaches it over TCP")
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := commandSandboxConfig{runtimeRoot: t.TempDir()}
	scratch, err := processguardian.CreateShellScratch(cfg.runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	claim := providerrequest.CommandClaim{Network: policyguard.NetworkScope{AllowedDomains: []string{"registry.npmjs.org"}}}
	sandbox, err := cfg.prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse(sandbox.spec.ProxyURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := sandbox.broker.Close(); err != nil {
		t.Fatal(err)
	}
	if competing, err := net.Listen("tcp4", proxy.Host); err == nil {
		_ = competing.Close()
		t.Fatal("broker port was free before the command stopped")
	}
	sandbox.close(processguardian.Result{Quiescent: true})
	competing, err := net.Listen("tcp", ":"+proxy.Port())
	if err != nil {
		t.Fatalf("broker port remained reserved after the command stopped: %v", err)
	}
	_ = competing.Close()
	if err := processguardian.ReleaseShellScratch(context.Background(), cfg.runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
}

func TestShellRequestMustBelongToARun(t *testing.T) {
	t.Parallel()
	req := ExecuteRequest{AttemptID: "attempt", InvocationID: "invocation", WorkspacePath: t.TempDir(), System: "system", Agent: "qa-validator"}
	if err := requirePrepareRequest(req); err == nil || !strings.Contains(err.Error(), "run") {
		t.Fatalf("a shell request without a run was accepted: %v", err)
	}
	req.Agent = "reviewer"
	if err := requirePrepareRequest(req); err != nil {
		t.Fatalf("a request without the shell needs no run: %v", err)
	}
}

// A networked command's JVMs get the agent and Maven its proxy settings,
// which name the credential without holding it; an offline command, or one
// whose agent jar is gone, gets neither.
func TestShellSandboxPointsJVMsAtTheCommandProxy(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, jdk, agents := filepath.Join(root, "workspace"), filepath.Join(root, "jdk"), filepath.Join(root, "java-agent")
	for _, directory := range []string{workspace, jdk, agents} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	agent := filepath.Join(agents, "agent.jar")
	if err := os.WriteFile(agent, []byte("jar"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := commandSandboxConfig{runtimeRoot: t.TempDir(), languages: []shelltools.Toolchain{
		{Name: shelltools.Java, Status: shelltools.Available, Roots: []string{jdk, agents}, Env: []string{"JAVA_HOME=" + jdk}, Agent: agent},
	}}
	scratch, err := processguardian.CreateShellScratch(cfg.runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = processguardian.ReleaseShellScratch(context.Background(), cfg.runtimeRoot, "request") })
	jvmVariables := func(sandbox *commandSandbox) []string {
		var names []string
		for _, entry := range sandbox.spec.Environment {
			if name, _, _ := strings.Cut(entry, "="); name != "JAVA_HOME" {
				names = append(names, entry)
			}
		}
		return names
	}
	offline, err := cfg.prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if extra := jvmVariables(offline); len(extra) != 0 || offline.mavenSettings != "" {
		t.Errorf("an offline command got %v and settings %q", extra, offline.mavenSettings)
	}
	offline.close(processguardian.Result{Quiescent: true})

	claim := providerrequest.CommandClaim{Network: policyguard.NetworkScope{AllowedDomains: []string{"repo.maven.apache.org"}}}
	sandbox, err := cfg.prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse(sandbox.spec.ProxyURL)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := proxy.User.Password()
	want := []string{
		"JAVA_TOOL_OPTIONS=" + processguardian.JavaAgentOptions(agent),
		"MAVEN_ARGS=" + processguardian.MavenSettingsArguments(scratch, filepath.Base(sandbox.mavenSettings)),
		"KINGDOM_PROXY_USER=" + proxy.User.Username(), "KINGDOM_PROXY_PASSWORD=" + password,
	}
	if got := jvmVariables(sandbox); !slices.Equal(got, want) {
		t.Errorf("JVM variables = %v, want %v", got, want)
	}
	if filepath.Dir(sandbox.mavenSettings) != scratch {
		t.Errorf("Maven settings %q are not in the request's scratch", sandbox.mavenSettings)
	}
	settings, err := os.ReadFile(sandbox.mavenSettings)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"<host>" + proxy.Hostname() + "</host>", "<port>" + proxy.Port() + "</port>", "${env.KINGDOM_PROXY_USER}", "${env.KINGDOM_PROXY_PASSWORD}"} {
		if !strings.Contains(string(settings), part) {
			t.Errorf("Maven settings lack %q:\n%s", part, settings)
		}
	}
	if strings.Contains(string(settings), password) {
		t.Error("Maven settings hold the proxy password")
	}
	sandbox.close(processguardian.Result{Quiescent: true})
	if _, err := os.Stat(sandbox.mavenSettings); !os.IsNotExist(err) {
		t.Errorf("Maven settings outlived the command: %v", err)
	}

	if err := os.Remove(agent); err != nil {
		t.Fatal(err)
	}
	withoutAgent, err := cfg.prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer withoutAgent.close(processguardian.Result{Quiescent: true})
	if extra := jvmVariables(withoutAgent); len(extra) != 0 {
		t.Errorf("a command whose agent jar is gone got %v", extra)
	}
}

// A server Kingdom runs in a workspace gets an agent shell's sandbox there,
// without network access and with its own scratch and home.
func TestServerSandboxIsAnOfflineShellSandbox(t *testing.T) {
	t.Parallel()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	toolchain, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := newCommandSandboxConfig([]string{toolchain}, nil)
	if err != nil {
		t.Fatal(err)
	}
	scratch, home := t.TempDir(), t.TempDir()
	spec, err := cfg.serverSandbox(context.Background(), workspace, workspace, scratch, home)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Workspace != workspace || spec.ScratchDir != scratch || spec.HomeDir != home || spec.TrackScratch || spec.ProxyURL != "" ||
		!slices.Contains(spec.ToolchainRoots, toolchain) || !slices.Contains(spec.ProtectedPaths, filepath.Join(workspace, ".git")) {
		t.Fatalf("server sandbox %+v", spec)
	}
	if err := os.Mkdir(filepath.Join(workspace, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.serverSandbox(context.Background(), workspace, filepath.Join(workspace, ".git"), t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("a server ran in Git's folder")
	}
}

// An install Kingdom runs gets the network it is given, through its own
// broker, which closing ends.
func TestKingdomCommandSandboxReachesItsNetworkThroughABroker(t *testing.T) {
	t.Parallel()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := commandSandboxConfig{runtimeRoot: t.TempDir()}
	sandbox, err := cfg.kingdomCommandSandbox(context.Background(), policyguard.NetworkScope{AllowedDomains: []string{"registry.npmjs.org"}}, workspace, workspace, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if sandbox.spec.ProxyURL == "" || sandbox.broker == nil || sandbox.spec.TrackScratch {
		t.Fatalf("install sandbox %+v", sandbox.spec)
	}
	sandbox.close(processguardian.Result{Quiescent: true})
}
