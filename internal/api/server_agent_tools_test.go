package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	gen "kingdom/internal/apigen"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/state"
)

func TestServerGetAgentToolsListsPathFoldersInOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shells use only the configured folders")
	}
	root, err := os.MkdirTemp(".", ".agent-tools-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if root, err = filepath.Abs(root); err != nil {
		t.Fatal(err)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	home, tools, extra, project := filepath.Join(root, "home"), filepath.Join(root, "opt", "node", "bin"), filepath.Join(root, "extra"), filepath.Join(root, "project")
	pyenv, asdf := filepath.Join(home, ".pyenv"), filepath.Join(home, ".asdf", "shims")
	shims := filepath.Join(pyenv, "shims")
	rustup := filepath.Join(home, ".rustup")
	for _, directory := range []string{tools, extra, project, shims, asdf, filepath.Join(pyenv, "versions", "3.12.8"), filepath.Join(rustup, "toolchains", "stable-aarch64-apple-darwin")} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	shim := "#!/usr/bin/env bash\nexport PYENV_ROOT=\"" + pyenv + "\"\nexec \"" + filepath.Join(pyenv, "libexec", "pyenv") + "\" exec \"$program\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shims, "python3"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(asdf, "node"), []byte("#!/usr/bin/env bash\nexec asdf exec node \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rustup, "settings.toml"), []byte("default_toolchain = \"stable-aarch64-apple-darwin\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := opencode.NewService(opencode.ServiceConfig{
		WorkDir: project, RuntimeRoot: filepath.Join(root, "runtime"), RunHomesRoot: filepath.Join(root, "homes"), Requests: providerrequest.NewAuthority(nil, nil), Sessions: state.NewProviderSessionLedger(nil),
		Env:                 []string{"HOME=" + home, "PATH=" + strings.Join([]string{tools, shims, asdf, "/usr/bin"}, string(os.PathListSeparator))},
		ShellToolchainRoots: []string{extra},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{ProviderService: service})

	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/agent-tools"})
	if res.Code != http.StatusOK {
		t.Fatalf("agent tools = %d (%s)", res.Code, res.Body.String())
	}
	var payload gen.AgentTools
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	shimsReason := "Only pyenv, rbenv, nodenv, goenv and jenv shims are supported."
	want := []gen.AgentToolFolder{
		{Path: tools, Status: gen.AgentToolFolderStatus("available")},
		{Path: shims, Status: gen.AgentToolFolderStatus("available")},
		{Path: asdf, Status: gen.AgentToolFolderStatus("left_out"), Reason: &shimsReason},
		{Path: "/usr/bin", Status: gen.AgentToolFolderStatus("system")},
	}
	if !slices.EqualFunc(payload.Folders, want, func(got, want gen.AgentToolFolder) bool {
		return got.Path == want.Path && got.Status == want.Status && (got.Reason == nil) == (want.Reason == nil) && (got.Reason == nil || *got.Reason == *want.Reason)
	}) {
		t.Errorf("folders = %+v, want %+v", payload.Folders, want)
	}
	if !slices.Equal(payload.ExtraFolders, []string{extra}) || payload.Home == nil || *payload.Home != home {
		t.Errorf("extra folders %v, home %v", payload.ExtraFolders, payload.Home)
	}
	if len(payload.Toolchains) != 2 || payload.Toolchains[0].Name != "Rust (rustup)" || payload.Toolchains[0].Path != rustup ||
		payload.Toolchains[0].Status != gen.AgentToolchainStatus("available") || payload.Toolchains[0].Detail == nil || *payload.Toolchains[0].Detail != "stable-aarch64-apple-darwin" {
		t.Errorf("toolchains = %+v, want rustup's default toolchain", payload.Toolchains)
	}
	if python := payload.Toolchains[len(payload.Toolchains)-1]; python.Name != "Python (pyenv)" || python.Path != pyenv ||
		python.Status != gen.AgentToolchainStatus("available") || python.Detail == nil || *python.Detail != "3.12.8" ||
		python.Note == nil || *python.Note != "Only installed versions are used." {
		t.Errorf("toolchains = %+v, want pyenv's installed versions", payload.Toolchains)
	}
}

func TestServerGetAgentToolsWithoutAProviderReturnsEmptyLists(t *testing.T) {
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{})
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/agent-tools"})
	if res.Code != http.StatusOK {
		t.Fatalf("agent tools = %d (%s)", res.Code, res.Body.String())
	}
	if body := strings.TrimSpace(res.Body.String()); body != `{"extra_folders":[],"folders":[],"toolchains":[]}` {
		t.Fatalf("body = %s, want empty lists, never null", body)
	}
}
