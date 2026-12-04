//go:build darwin || linux

package trackedfs

import (
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/securefs"
)

func TestRecordedTypeOfLinks(t *testing.T) {
	for _, test := range []struct{ path, target, want string }{
		{"docs/guide.md", "/shared/guide.md", TypeLink},
		{"opencode.json", "/shared/opencode.json", TypeLink},
		{"node_modules", "shared", ""},
		{"app/.venv", "../shared", ""},
		{".git", "shared", ""},
		{"AGENTS.md", "docs/rules.md", TypeLink},
		{"app/AGENTS.md", "../AGENTS.md", TypeLink},
		{"AGENTS.md", "../../AGENTS.md", TypeLink},
		{"AGENTS.md", "/shared/AGENTS.md", ""},
		{"app/agents.md", "../../shared/AGENTS.md", ""},
		{".gitignore", "/shared/ignore", ""},
		{"app/.rgignore", "../../shared/ignore", ""},
		{".ignore", "config/ignore", TypeLink},
	} {
		t.Run(test.path+" to "+test.target, func(t *testing.T) {
			directory := t.TempDir()
			link := filepath.Join(directory, test.path)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(test.target, link); err != nil {
				t.Fatal(err)
			}
			root, err := securefs.OpenRoot(directory)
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
