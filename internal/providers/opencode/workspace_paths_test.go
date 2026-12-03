package opencode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileToolPathsStayInsideTheWorkspace(t *testing.T) {
	project := realTempDir(t)
	workspace := filepath.Join(project, ".kingdom", "runtime", "copy")
	writeFile(t, "x", workspace, "src", "app.js")
	writeFile(t, "x", workspace, "nested", ".kingdom", "config.yaml")
	writeFile(t, "x", workspace, ".git", "config")
	writeFile(t, "x", project, "project.txt")
	for name, target := range map[string]string{
		"inside": "src", "inside-absolute": filepath.Join(workspace, "src"), "outside": project,
		"missing": filepath.Join(project, "missing"), "state": "nested/.kingdom", "metadata": ".git", "loop": "loop",
	} {
		if err := os.Symlink(target, filepath.Join(workspace, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		"", ".", "src/app.js", "./src/../src/app.js", filepath.Join(workspace, "src", "app.js"), "new/deep/file.txt",
		"inside/app.js", "inside/new.txt", "inside-absolute/app.js", "outside/../src/app.js", ".gitignore", "kingdom", "~notes.txt", "opencode.json",
	} {
		for _, tool := range []string{"read", "write"} {
			if err := checkFileTool(workspace, tool, []string{path}); err != nil {
				t.Errorf("%s %q was refused: %v", tool, path, err)
			}
		}
	}
	for _, path := range []string{
		"..", "../copy-2/x", "src/../../x", project, filepath.Join(project, "project.txt"), filepath.Join(project, "new.txt"), workspace + "-2",
		"~", "~/x", "outside", "outside/project.txt", "outside/new/file.txt", "missing", "missing/x", "loop", "src/app.js/x", "bad\x00name",
		"nested/.kingdom", "nested/.kingdom/config.yaml", "nested/.KINGDOM/config.yaml", ".kingdom", ".Kingdom/new", "state/config.yaml",
	} {
		for _, tool := range []string{"read", "write"} {
			if err := checkFileTool(workspace, tool, []string{"src/app.js", path}); err == nil {
				t.Errorf("%s %q was allowed", tool, path)
			}
		}
	}
	for _, path := range []string{".git", ".git/config", ".GIT/config", "src/.git", "metadata/hooks/new"} {
		for tool, allowed := range map[string]bool{"read": true, "grep": true, "glob": true, "write": false, "edit": false, "patch": false} {
			if err := checkFileTool(workspace, tool, []string{path}); (err == nil) != allowed {
				t.Errorf("%s %q: allowed=%t err=%v", tool, path, err == nil, err)
			}
		}
	}
	if err := checkFileTool(workspace, "read", nil); err == nil {
		t.Error("a call without reported paths was allowed")
	}
	if err := checkFileTool(workspace, "read", []string{project}); err == nil || !strings.Contains(err.Error(), "use a path inside "+workspace) {
		t.Errorf("the refusal must name the folder to use: %v", err)
	}
}
