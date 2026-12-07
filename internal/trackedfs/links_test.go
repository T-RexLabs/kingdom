//go:build darwin || linux

package trackedfs

import (
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/securefs"
)

func TestRecordedTypeOfLinks(t *testing.T) {
	outside := t.TempDir()
	for _, name := range []string{"AGENTS.md", "ignore"} {
		if err := os.WriteFile(filepath.Join(outside, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shared := filepath.Join(outside, "AGENTS.md")
	for _, test := range []struct {
		name, path string
		links      map[string]string
		want       string
	}{
		{"ordinary name outside", "guide.md", map[string]string{"guide.md": shared}, TypeLink},
		{"generated folder", "node_modules", map[string]string{"node_modules": "real"}, ""},
		{"nested generated folder", "app/.venv", map[string]string{"app/.venv": "../real"}, ""},
		{"protected folder", ".git", map[string]string{".git": "real"}, ""},
		{"inside", "AGENTS.md", map[string]string{"AGENTS.md": "real/rules.md"}, TypeLink},
		{"inside in two steps", "app/AGENTS.md", map[string]string{"app/AGENTS.md": "../CLAUDE.md", "CLAUDE.md": "real/rules.md"}, TypeLink},
		{"missing target", "AGENTS.md", map[string]string{"AGENTS.md": "missing"}, TypeLink},
		{"ignore file inside", ".ignore", map[string]string{".ignore": "real/rules.md"}, TypeLink},
		{"outside", "AGENTS.md", map[string]string{"AGENTS.md": shared}, ""},
		{"outside in other case", "app/agents.md", map[string]string{"app/agents.md": shared}, ""},
		{"outside through a file link", "AGENTS.md", map[string]string{"AGENTS.md": "CLAUDE.md", "CLAUDE.md": shared}, ""},
		{"outside through a folder link", "AGENTS.md", map[string]string{"AGENTS.md": "docs/AGENTS.md", "docs": outside}, ""},
		{"ignore file outside", ".gitignore", map[string]string{".gitignore": filepath.Join(outside, "ignore")}, ""},
		{"ignore file outside through a folder link", ".rgignore", map[string]string{".rgignore": "docs/ignore", "docs": outside}, ""},
		{"folder above", "AGENTS.md", map[string]string{"AGENTS.md": "../../AGENTS.md"}, TypeLink},
		{"ignore file in a folder above", ".gitignore", map[string]string{".gitignore": "../../AGENTS.md"}, ""},
		{"next to the project", "AGENTS.md", map[string]string{"AGENTS.md": "../other/AGENTS.md"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := t.TempDir()
			project := filepath.Join(repository, "packages", "app")
			for _, file := range []string{filepath.Join(repository, "AGENTS.md"), filepath.Join(repository, "packages", "other", "AGENTS.md"), filepath.Join(project, "real", "rules.md"), filepath.Join(project, "app", "main.txt")} {
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for link, target := range test.links {
				if err := os.Symlink(target, filepath.Join(project, link)); err != nil {
					t.Fatal(err)
				}
			}
			root, err := securefs.OpenRoot(project)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if got, err := RecordedType(root, test.path, securefs.EntryTypeSymlink); err != nil || got != test.want {
				t.Fatalf("recorded as %q, err=%v, want %q", got, err, test.want)
			}
		})
	}
}

// An agent's folder is a copy, where this would lead back to the project.
func TestRecordedTypeLeavesOutInstructionsLinkedByAbsolutePath(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "CLAUDE.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(project, "CLAUDE.md"), filepath.Join(project, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	root, err := securefs.OpenRoot(project)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if got, err := RecordedType(root, "AGENTS.md", securefs.EntryTypeSymlink); err != nil || got != "" {
		t.Fatalf("recorded as %q, err=%v", got, err)
	}
}
