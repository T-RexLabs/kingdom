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
	shims := filepath.Join(home, ".pyenv", "shims")
	for _, directory := range []string{tools, extra, project, shims} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	service, err := opencode.NewService(opencode.ServiceConfig{
		WorkDir: project, RuntimeRoot: filepath.Join(root, "runtime"), Requests: providerrequest.NewAuthority(nil, nil),
		Env:                 []string{"HOME=" + home, "PATH=" + strings.Join([]string{tools, shims, "/usr/bin"}, string(os.PathListSeparator))},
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
	shimsReason := "Version manager shims aren't supported yet."
	want := []gen.AgentToolFolder{
		{Path: tools, Status: gen.AgentToolFolderStatus("available")},
		{Path: shims, Status: gen.AgentToolFolderStatus("left_out"), Reason: &shimsReason},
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
}

func TestServerGetAgentToolsWithoutAProviderReturnsEmptyLists(t *testing.T) {
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{})
	res := performJSONRequest(t, handler, requestSpec{method: http.MethodGet, path: "/api/v1/agent-tools"})
	if res.Code != http.StatusOK {
		t.Fatalf("agent tools = %d (%s)", res.Code, res.Body.String())
	}
	if body := strings.TrimSpace(res.Body.String()); body != `{"extra_folders":[],"folders":[]}` {
		t.Fatalf("body = %s, want empty lists, never null", body)
	}
}
