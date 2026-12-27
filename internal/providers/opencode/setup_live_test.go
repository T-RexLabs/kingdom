//go:build darwin || linux

package opencode

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
	"kingdom/internal/processguardian"
	"kingdom/internal/trackedfs"
)

// A preview's setup installs dependencies through the builder's network
// while the workspace stays read-only but for its generated folders:
//
//	KINGDOM_TEST_LIVE_SETUP=1 go test ./internal/providers/opencode -run LiveSetup
func TestLiveSetupInstallsThroughTheBuildersNetwork(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_LIVE_SETUP") != "1" {
		t.Skip("set KINGDOM_TEST_LIVE_SETUP=1 to install from the public registries")
	}
	policies := filepath.Join("..", "..", "..", "policies")
	guard, err := policyguard.LoadFromFiles(filepath.Join(policies, "role_policy.yaml"), filepath.Join(policies, "network_policy.yaml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution)
	cfg, err := newCommandSandboxConfig(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.runtimeRoot = t.TempDir()
	cfg.tools, cfg.languages, cfg.home = discoverShellTools(os.Environ(), nil)
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: cfg.runtimeRoot, CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, install := range []struct {
		name, prepare, command, installed string
		files                             map[string]string
	}{
		{
			name: "npm ci", prepare: "npm install --package-lock-only --no-audit --no-fund", command: "npm ci --no-audit --no-fund",
			installed: "node_modules/left-pad/package.json",
			files:     map[string]string{"package.json": `{"name":"setup-probe","private":true,"dependencies":{"left-pad":"1.3.0"}}`},
		},
		{
			name: "go mod download", prepare: "go mod tidy", command: "go mod download && go list -m rsc.io/quote > modules.txt 2>&1; test ! -e modules.txt && echo source-write-refused",
			files: map[string]string{"go.mod": "module setupprobe\n\ngo 1.21\n", "main.go": "package main\n\nimport \"rsc.io/quote\"\n\nfunc main() { println(quote.Go()) }\n"},
		},
	} {
		t.Run(install.name, func(t *testing.T) {
			folder, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for name, content := range install.files {
				if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			prepare := exec.CommandContext(t.Context(), "/bin/sh", "-c", install.prepare)
			prepare.Dir, prepare.Env = folder, append(os.Environ(), "GOFLAGS=-mod=mod", "GOMODCACHE="+writableTempDir(t))
			if output, err := prepare.CombinedOutput(); err != nil {
				t.Fatalf("prepare the lockfile: %v\n%s", err, output)
			}
			_ = os.RemoveAll(filepath.Join(folder, "node_modules"))
			home := writableTempDir(t)
			if err := processguardian.CreateHomeFolders(home); err != nil {
				t.Fatal(err)
			}
			sandbox, err := cfg.kingdomCommandSandbox(t.Context(), scope, folder, folder, t.TempDir(), home)
			if err != nil {
				t.Fatal(err)
			}
			sandbox.spec.ReadOnlyWorkspace = true
			sandbox.spec.WritableNames = trackedfs.GeneratedDirectoryNames()
			if install.installed != "" {
				// Linux grants only the writable folders that exist.
				if err := os.Mkdir(filepath.Join(folder, "node_modules"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			started := time.Now()
			handle, err := runner.Start(ctx, processguardian.Command{Path: "/bin/sh", Args: []string{"-c", install.command}, Dir: folder, Sandbox: &sandbox.spec}, func(context.Context, processguardian.Ownership) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			_ = handle.Stdin().Close()
			var stderr strings.Builder
			copied := make(chan struct{})
			go func() { _, _ = io.Copy(&stderr, handle.Stderr()); close(copied) }()
			output, _ := io.ReadAll(handle.Stdout())
			<-copied
			result, err := handle.Wait(ctx)
			sandbox.close(result)
			if err != nil || result.ExitCode != 0 {
				t.Fatalf("%s: exit %d, %v\n%s%s", install.command, result.ExitCode, err, output, stderr.String())
			}
			t.Logf("%s installed in %s", install.name, time.Since(started).Round(time.Millisecond))
			if install.installed != "" {
				if _, err := os.Stat(filepath.Join(folder, install.installed)); err != nil {
					t.Fatalf("not installed: %v\n%s", err, output)
				}
			} else if string(output) != "source-write-refused\n" {
				t.Fatalf("the install could write a source file: %q", output)
			}
		})
	}
}

// writableTempDir is a temporary folder whose read-only contents, such as
// Go's module cache, are made writable before it is removed.
func writableTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err == nil {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
	return dir
}
