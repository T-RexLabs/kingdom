package guardedshell

import (
	"context"
	"kingdom/internal/core/policyguard"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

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
	cfg := SandboxConfig{RuntimeRoot: t.TempDir()}
	scratch, err := processguardian.CreateShellScratch(cfg.RuntimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	sandbox, err := cfg.Prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sandbox.Spec.ProtectedPaths, filepath.Join(workspace, ".kingdom")) {
		t.Fatalf("missing reserved paths: %v", sandbox.Spec.ProtectedPaths)
	}
	if runtime.GOOS == "linux" {
		if !slices.Contains(sandbox.Spec.ReservedNames, ".git") || slices.Contains(sandbox.Spec.ProtectedPaths, nestedGit) {
			t.Fatalf("Linux guardian must discover nested reserved paths: %+v", sandbox.Spec)
		}
	} else if !slices.Contains(sandbox.Spec.ProtectedPaths, nestedGit) {
		t.Fatalf("missing nested reserved path: %v", sandbox.Spec.ProtectedPaths)
	}
	if sandbox.Spec.ScratchDir != scratch || sandbox.Spec.HomeDir != home || !sandbox.Spec.TrackScratch || sandbox.Spec.ProxyURL != "" {
		t.Fatalf("unexpected scratch or proxy configuration: %+v", sandbox.Spec)
	}
	if _, err := cfg.Prepare(context.Background(), workspace, nestedGit, providerrequest.CommandClaim{}, scratch, home); err == nil {
		t.Fatal("admitted a working directory inside protected Git state")
	}
	if _, err := cfg.Prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, filepath.Join(workspace, "nested"), home); err == nil {
		t.Fatal("admitted a scratch directory inside the workspace")
	}
	if _, err := cfg.Prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, filepath.Join(workspace, "nested")); err == nil {
		t.Fatal("admitted a home directory inside the workspace")
	}
	sandbox.Close(processguardian.Result{Quiescent: true})
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("a finished command removed its request's scratch: %v", err)
	}
	if err := processguardian.ReleaseShellScratch(context.Background(), cfg.RuntimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("request scratch stayed after its release: %v", err)
	}
}

func TestShellSandboxReleasesBrokerPortWhenCommandStops(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("the broker port is reserved only where the shell reaches it over TCP")
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := SandboxConfig{RuntimeRoot: t.TempDir()}
	scratch, err := processguardian.CreateShellScratch(cfg.RuntimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	claim := providerrequest.CommandClaim{Network: policyguard.NetworkScope{AllowedDomains: []string{"registry.npmjs.org"}}}
	sandbox, err := cfg.Prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse(sandbox.Spec.ProxyURL)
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
	sandbox.Close(processguardian.Result{Quiescent: true})
	competing, err := net.Listen("tcp", ":"+proxy.Port())
	if err != nil {
		t.Fatalf("broker port remained reserved after the command stopped: %v", err)
	}
	_ = competing.Close()
	if err := processguardian.ReleaseShellScratch(context.Background(), cfg.RuntimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
}

func TestShellSandboxPointsJVMsAtTheCommandProxy(t *testing.T) {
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
	cfg := SandboxConfig{RuntimeRoot: t.TempDir(), languages: []shelltools.Toolchain{
		{Name: shelltools.Java, Status: shelltools.Available, Roots: []string{jdk, agents}, Env: []string{"JAVA_HOME=" + jdk}, Agent: agent},
	}}
	scratch, err := processguardian.CreateShellScratch(cfg.RuntimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = processguardian.ReleaseShellScratch(context.Background(), cfg.RuntimeRoot, "request") })
	jvmVariables := func(sandbox *Sandbox) []string {
		var names []string
		for _, entry := range sandbox.Spec.Environment {
			if name, _, _ := strings.Cut(entry, "="); name != "JAVA_HOME" {
				names = append(names, entry)
			}
		}
		return names
	}
	offline, err := cfg.Prepare(context.Background(), workspace, workspace, providerrequest.CommandClaim{}, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if extra := jvmVariables(offline); len(extra) != 0 || offline.mavenSettings != "" {
		t.Errorf("an offline command got %v and settings %q", extra, offline.mavenSettings)
	}
	offline.Close(processguardian.Result{Quiescent: true})

	claim := providerrequest.CommandClaim{Network: policyguard.NetworkScope{AllowedDomains: []string{"repo.maven.apache.org"}}}
	sandbox, err := cfg.Prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse(sandbox.Spec.ProxyURL)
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
	sandbox.Close(processguardian.Result{Quiescent: true})
	if _, err := os.Stat(sandbox.mavenSettings); !os.IsNotExist(err) {
		t.Errorf("Maven settings outlived the command: %v", err)
	}

	if err := os.Remove(agent); err != nil {
		t.Fatal(err)
	}
	withoutAgent, err := cfg.Prepare(context.Background(), workspace, workspace, claim, scratch, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer withoutAgent.Close(processguardian.Result{Quiescent: true})
	if extra := jvmVariables(withoutAgent); len(extra) != 0 {
		t.Errorf("a command whose agent jar is gone got %v", extra)
	}
}
