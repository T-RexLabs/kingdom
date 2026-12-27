package preview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDeclaration(t *testing.T, content string) string {
	t.Helper()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, DeclarationFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return workspace
}

func TestReadDeclarationTakesThePreviewAndItsDefaults(t *testing.T) {
	workspace := writeDeclaration(t, `preview:
  command: npm run dev -- --port "$PORT" --strictPort
  cwd: web
  env:
    NODE_ENV: development
  ready: /health
  start_timeout: 90
`)
	declaration, err := ReadDeclaration(workspace)
	if err != nil {
		t.Fatal(err)
	}
	want := Declaration{Command: `npm run dev -- --port "$PORT" --strictPort`, Dir: "web", Env: map[string]string{"NODE_ENV": "development"}, Ready: "/health", StartTimeout: 90 * time.Second}
	if declaration.Command != want.Command || declaration.Dir != want.Dir || declaration.Env["NODE_ENV"] != "development" || len(declaration.Env) != 1 ||
		declaration.Ready != want.Ready || declaration.StartTimeout != want.StartTimeout {
		t.Fatalf("declaration %+v, want %+v", declaration, want)
	}
	minimal, err := ReadDeclaration(writeDeclaration(t, "preview:\n  command: vite\n"))
	if err != nil {
		t.Fatal(err)
	}
	if minimal.Dir != "." || minimal.Ready != "/" || minimal.StartTimeout != defaultStartTimeout || len(minimal.Env) != 0 {
		t.Fatalf("defaults %+v", minimal)
	}
}

func TestReadDeclarationRefusesWhatItCannotRun(t *testing.T) {
	for name, content := range map[string]string{
		"no preview":       "other: true\n",
		"unknown field":    "preview:\n  command: vite\n  port: 3000\n",
		"unknown top":      "preview:\n  command: vite\nextra: 1\n",
		"empty command":    "preview:\n  command: \"  \"\n",
		"PORT in env":      "preview:\n  command: vite\n  env:\n    PORT: \"3000\"\n",
		"HOME in env":      "preview:\n  command: vite\n  env:\n    HOME: /tmp\n",
		"proxy in env":     "preview:\n  command: vite\n  env:\n    https_proxy: http://example.com\n",
		"bad env name":     "preview:\n  command: vite\n  env:\n    BAD-NAME: x\n",
		"env not string":   "preview:\n  command: vite\n  env:\n    DEBUG: true\n",
		"absolute cwd":     "preview:\n  command: vite\n  cwd: /etc\n",
		"escaping cwd":     "preview:\n  command: vite\n  cwd: ../outside\n",
		"ready not a path": "preview:\n  command: vite\n  ready: health\n",
		"timeout too long": "preview:\n  command: vite\n  start_timeout: 3600\n",
		"timeout a string": "preview:\n  command: vite\n  start_timeout: 60s\n",
		"not YAML":         "preview: [\n",
	} {
		if _, err := ReadDeclaration(writeDeclaration(t, content)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadDeclarationReadsOnlyARegularFileInTheWorkspace(t *testing.T) {
	if _, err := ReadDeclaration(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no "+DeclarationFile) {
		t.Fatalf("missing file: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(outside, []byte("preview:\n  command: vite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(workspace, DeclarationFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDeclaration(workspace); err == nil {
		t.Fatal("followed a link out of the workspace")
	}
	large := writeDeclaration(t, "preview:\n  command: vite\n"+strings.Repeat("# padding\n", 10000))
	if _, err := ReadDeclaration(large); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("large file: %v", err)
	}
}

func TestReadDeclarationTakesTheSetup(t *testing.T) {
	declaration, err := ReadDeclaration(writeDeclaration(t, `preview:
  command: vite
  setup:
    command: npm ci
    inputs: [package-lock.json, web/package-lock.json]
    timeout: 900
`))
	if err != nil {
		t.Fatal(err)
	}
	setup := declaration.Setup
	if setup == nil || setup.Command != "npm ci" || len(setup.Inputs) != 2 || setup.Inputs[1] != filepath.Join("web", "package-lock.json") || setup.Timeout != 900*time.Second {
		t.Fatalf("setup %+v", setup)
	}
	plain, err := ReadDeclaration(writeDeclaration(t, "preview:\n  command: vite\n  setup:\n    command: npm ci\n"))
	if err != nil || plain.Setup == nil || plain.Setup.Timeout != defaultSetupTimeout || len(plain.Setup.Inputs) != 0 {
		t.Fatalf("defaults %+v, %v", plain.Setup, err)
	}
	for name, content := range map[string]string{
		"escaping input":  "preview:\n  command: vite\n  setup:\n    command: npm ci\n    inputs: [../package-lock.json]\n",
		"absolute input":  "preview:\n  command: vite\n  setup:\n    command: npm ci\n    inputs: [/etc/passwd]\n",
		"no command":      "preview:\n  command: vite\n  setup:\n    inputs: [package-lock.json]\n",
		"unknown field":   "preview:\n  command: vite\n  setup:\n    command: npm ci\n    cache: true\n",
		"timeout too big": "preview:\n  command: vite\n  setup:\n    command: npm ci\n    timeout: 7200\n",
	} {
		if _, err := ReadDeclaration(writeDeclaration(t, content)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
