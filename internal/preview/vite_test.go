//go:build darwin || linux

package preview

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/foldergate"
	"kingdom/internal/processguardian"
)

// viteAppEnv names a Vite app with its node_modules installed for this
// platform. The test runs it as a run's preview under the real sandbox:
//
//	KINGDOM_TEST_PREVIEW_VITE=/path/to/vite-app go test ./internal/preview -run Vite
const viteAppEnv = "KINGDOM_TEST_PREVIEW_VITE"

// toolchainSandboxes give the server the Node toolchain, as an agent's
// shell has it.
type toolchainSandboxes struct {
	testSandboxes
	roots, path []string
}

func (s toolchainSandboxes) ServerSandbox(_ context.Context, workspace, _, scratch, home string) (processguardian.SandboxSpec, error) {
	return processguardian.SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home, ToolchainRoots: s.roots, Path: s.path}, nil
}

// Vite answers under the sandbox, and an edit reaches what it serves, so
// its file watcher works: by polling on macOS, by inotify on Linux.
func TestViteServesEditsAsAPreview(t *testing.T) {
	app := os.Getenv(viteAppEnv)
	if app == "" {
		t.Skipf("set %s to a Vite app with node_modules installed", viteAppEnv)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	if node, err = filepath.EvalSymlinks(node); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(node)
	f := newPreviewFixture(t, "preview:\n  command: exec node_modules/.bin/vite --port \"$PORT\" --strictPort\n  start_timeout: 60\n")
	f.manager.cfg.Sandboxes = toolchainSandboxes{testSandboxes: testSandboxes{gates: foldergate.New()}, roots: []string{filepath.Dir(bin)}, path: []string{bin}}
	if output, err := exec.Command("cp", "-R", app+"/.", f.runs.folder).CombinedOutput(); err != nil {
		t.Fatalf("copy the app: %v %s", err, output)
	}
	_, _, unsubscribe, err := f.manager.Subscribe("run_1")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	started := time.Now()
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	ready := f.waitFor(t, StateReady)
	t.Logf("ready in %s", time.Since(started).Round(time.Millisecond))
	if page := get(t, ready.URL); !strings.Contains(page, "<title>Preview Vite App</title>") {
		t.Fatalf("the preview served %q", page)
	}
	module := ready.URL + "src/main.js"
	if source := get(t, module); !strings.Contains(source, "version one") {
		t.Fatalf("the module served %q", source)
	}
	if err := os.WriteFile(filepath.Join(f.runs.folder, "src", "main.js"), []byte(`document.getElementById("greeting").textContent = "version two";`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited := time.Now()
	for !strings.Contains(get(t, module), "version two") {
		if time.Since(edited) > 15*time.Second {
			t.Fatalf("the edit did not reach the preview:\n%s", strings.Join(f.manager.Status("run_1").Output, "\n"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("edit served after %s", time.Since(edited).Round(time.Millisecond))
	stopping := time.Now()
	if _, err := f.manager.Stop(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	t.Logf("stopped with proof in %s", time.Since(stopping).Round(time.Millisecond))
}
