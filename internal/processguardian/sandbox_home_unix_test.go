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
	if err := CreateHomeFolders(home); err != nil {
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

// requireVersionManagerShim runs a pyenv-style shim from PATH: the shim names
// its manager's root and runs the manager, which runs the version the
// workspace pins from a version folder linked outside the root. The root
// stays read-only.
func requireVersionManagerShim(t *testing.T, runner *Runner, workspace string) {
	t.Helper()
	tools, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, python := filepath.Join(tools, "pyenv"), filepath.Join(tools, "python-1.0")
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "shims", "tool"), "#!/bin/sh\nprogram=\"${0##*/}\"\nexport PYENV_ROOT=\""+root+"\"\nexec \""+filepath.Join(root, "libexec", "pyenv")+"\" exec \"$program\" \"$@\"\n")
	write(filepath.Join(root, "libexec", "pyenv"), "#!/bin/sh\nshift\nprogram=$1\nshift\nexec \"$PYENV_ROOT/versions/$(cat .python-version)/bin/$program\" \"$@\"\n")
	write(filepath.Join(python, "bin", "tool"), "#!/bin/sh\necho tool 1.0\n")
	if err := os.MkdirAll(filepath.Join(root, "versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(python, filepath.Join(root, "versions", "1.0")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".python-version"), []byte("1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", `tool && echo "$PYENV_ROOT" && ! touch "$PYENV_ROOT/versions/new" 2>/dev/null`}, Dir: workspace,
		Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), Path: []string{filepath.Join(root, "shims")},
			ToolchainRoots: []string{root, python}, Environment: []string{"PYENV_ROOT=" + root},
		},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 || string(output) != "tool 1.0\n"+root+"\n" {
		t.Fatalf("result %+v, error %v, output %q", result, err, output)
	}
}

// requireRunHomeLinkToToolchain runs a program through a link in the run's
// home to a toolchain root, as corepack finds the versions linked into its
// cache and rustup its toolchains. The linked folder stays read-only, and a
// version that isn't installed can still go beside the link.
func requireRunHomeLinkToToolchain(t *testing.T, runner *Runner, workspace string) {
	t.Helper()
	tools, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateHomeFolders(home); err != nil {
		t.Fatal(err)
	}
	version := filepath.Join(tools, "pnpm-1.0")
	if err := os.MkdirAll(filepath.Join(version, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(version, "bin", "pnpm"), []byte("#!/bin/sh\necho pnpm 1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".cache", "node", "corepack", "v1", "pnpm", "1.0")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(version, link); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	handle, err := runner.Start(ctx, Command{
		Path: "/bin/sh", Args: []string{"-c", `v="$XDG_CACHE_HOME/node/corepack/v1/pnpm/1.0" && "$v/bin/pnpm" && ! touch "$v/new" 2>/dev/null && mkdir "${v%/*}/2.0"`}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: home, ToolchainRoots: []string{version}},
	}, func(context.Context, Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	output, err := io.ReadAll(handle.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if result, err := handle.Wait(ctx); err != nil || result.ExitCode != 0 || string(output) != "pnpm 1.0\n" {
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
	// Match the proxy's status line: the output also carries temporary paths,
	// whose random digits can contain any status code.
	if !strings.Contains(string(output), "HTTP/1.1 403") || strings.Contains(string(output), "HTTP/1.1 407") {
		t.Fatalf("the JVM did not reach the broker with its credential:\n%s", output)
	}
}
