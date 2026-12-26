//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/javaagent"
	"kingdom/internal/testutil"
)

// requireRunHomeSharedAndTempPrivate runs two commands that share a home but
// not a scratch, as two requests of one run do: the second finds what the
// first left in $HOME and its runtime folder, never what it left in $TMPDIR.
// The home's folders exist, as a run home's do.
func requireRunHomeSharedAndTempPrivate(t *testing.T, runner *Runner, workspace string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := createHomeFolders(home); err != nil {
		t.Fatal(err)
	}
	run := func(script string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		handle, err := runner.Start(ctx, Command{
			Path: "/bin/sh", Args: []string{"-c", script}, Dir: workspace,
			Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: home},
		}, func(context.Context, Ownership) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		_ = handle.Stdin().Close()
		output, err := io.ReadAll(handle.Stdout())
		if err != nil {
			t.Fatal(err)
		}
		if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 {
			t.Fatalf("%q: %+v, %v, output %q", script, result, err, output)
		}
		return string(output)
	}
	run(`echo cache > "$XDG_CACHE_HOME/kept" && echo lock > "$XDG_RUNTIME_DIR/lock" && echo temp > "$TMPDIR/private" && test "$(stat -c %a "$XDG_RUNTIME_DIR" 2>/dev/null || stat -f %Lp "$XDG_RUNTIME_DIR")" = 700`)
	if output := run(`cat "$XDG_CACHE_HOME/kept" "$XDG_RUNTIME_DIR/lock"; test -e "$TMPDIR/private" && echo leaked; true`); output != "cache\nlock\n" {
		t.Fatalf("second command saw %q, want the home's files and not the first command's temporary file", output)
	}
	if _, err := os.Stat(filepath.Join(home, ".cache", "kept")); err != nil {
		t.Fatalf("the cache is not in the run home: %v", err)
	}
	// A command can replace a home folder with a link to a host folder; the
	// next command's launch must not create anything there.
	outside := t.TempDir()
	run(`rm -rf "$HOME/.local" && ln -s "` + outside + `" "$HOME/.local"`)
	run(`true`)
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("a launch created %v in the folder a planted link names (%v)", entries, err)
	}
}

// requireToolchainVariable runs a program that a toolchain variable names, as
// Maven finds java through JAVA_HOME.
func requireToolchainVariable(t *testing.T, runner *Runner, workspace string) {
	t.Helper()
	tools, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jdk := filepath.Join(tools, "jdk")
	if err := os.MkdirAll(filepath.Join(jdk, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jdk, "bin", "java"), []byte("#!/bin/sh\necho from-jdk\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", `"$JAVA_HOME/bin/java"`}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + jdk}},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 || string(output) != "from-jdk\n" {
		t.Fatalf("result %+v, error %v, output %q", result, err, output)
	}
}

// requireJVMReachesBroker runs a JVM with the agent Kingdom builds, loaded
// through the variable Kingdom sets. It must reach the command's broker and
// pass its credential: the broker then refuses a host outside the policy
// (403), where a JVM without the agent can't connect or authenticate.
// withBroker gives the command its broker. Skipped without a JDK.
func requireJVMReachesBroker(t *testing.T, runner *Runner, workspace string, withBroker func(*SandboxSpec)) {
	t.Helper()
	jdk := os.Getenv("JAVA_HOME")
	if _, err := os.Stat(filepath.Join(jdk, "bin", "javac")); jdk == "" || err != nil {
		t.Skip("set JAVA_HOME to a JDK to run Java in the sandbox")
	}
	jdk, err := filepath.EvalSymlinks(jdk)
	if err != nil {
		t.Fatal(err)
	}
	agents, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), testutil.HangTimeout)
	defer cancel()
	jar, err := javaagent.Build(ctx, jdk, agents)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "Probe.java"), []byte(`
public class Probe { public static void main(String[] a) throws Exception {
  java.net.HttpURLConnection c = (java.net.HttpURLConnection) new java.net.URI("https://outside.example/").toURL().openConnection();
  try { System.out.println("status " + c.getResponseCode()); } catch (java.io.IOException e) { System.out.println(e); }
}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := &SandboxSpec{
		Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), ToolchainRoots: []string{jdk, agents},
		Environment: []string{"JAVA_HOME=" + jdk, "JAVA_TOOL_OPTIONS=" + JavaAgentOptions(jar)},
	}
	withBroker(spec)
	handle, err := runner.Start(ctx, Command{Path: "/bin/sh", Args: []string{"-c", `"$JAVA_HOME/bin/java" Probe.java 2>&1`}, Dir: workspace, Sandbox: spec},
		func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 {
		t.Fatalf("result %+v, error %v, output %s", result, err, output)
	}
	if !strings.Contains(string(output), "403") || strings.Contains(string(output), "407") {
		t.Fatalf("the JVM did not reach the broker with its credential:\n%s", output)
	}
}
