package shelltools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverSharesPathFoldersAndTheirInstallFolders(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	home := at("home")
	program := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}

	// A version folder with a real program and a linked one (nvm).
	node := at("home", ".nvm", "versions", "node", "v1")
	program(filepath.Join(node, "bin", "node"))
	program(filepath.Join(node, "lib", "node_modules", "npm", "bin", "npm-cli.js"))
	link("../lib/node_modules/npm/bin/npm-cli.js", filepath.Join(node, "bin", "npm"))
	// A prefix whose bin links into kegs that link to each other (Homebrew).
	program(at("brew", "Cellar", "go", "1", "libexec", "bin", "go"))
	link("../Cellar/go/1/libexec/bin/go", at("brew", "bin", "go"))
	file(at("brew", "var", "postgres", "data"))
	// Bin folders directly in home sit beside credentials.
	program(at("home", ".cargo", "bin", "cargo-tool"))
	file(at("home", ".cargo", "credentials.toml"))
	program(at("home", ".local", "bin", "standalone"))
	file(at("home", ".local", "share", "app", "auth.json"))
	// A program linked out of a home-level bin into its own folders (pipx, Docker).
	program(at("home", ".local", "pipx", "venvs", "poetry", "bin", "poetry"))
	link("../pipx/venvs/poetry/bin/poetry", at("home", ".local", "bin", "poetry"))
	program(at("apps", "Docker.app", "Contents", "Resources", "bin", "docker"))
	link(at("apps", "Docker.app", "Contents", "Resources", "bin", "docker"), at("home", ".docker", "bin", "docker"))
	file(at("home", ".docker", "config.json"))
	// A program linked into an application's folder in home, beside its token.
	program(at("home", ".config", "app", "run"))
	file(at("home", ".config", "app", "token"))
	link(at("home", ".config", "app", "run"), at("home", ".local", "bin", "app"))
	// A PATH folder reached through a link (sdkman's current).
	program(at("home", ".sdkman", "candidates", "java", "25", "bin", "java"))
	link("25", at("home", ".sdkman", "candidates", "java", "current"))
	// Left out: shims, a protected project, a program linked into it.
	program(at("home", ".pyenv", "shims", "python3"))
	program(at("project", "bin", "tool"))
	program(at("tools", "bin", "local"))
	link(at("project", "bin", "tool"), at("tools", "bin", "tool"))
	// System folders keep their place and are not scanned.
	program(at("system", "bin", "sh"))

	entries := []string{
		filepath.Join(node, "bin"),
		at("home", ".pyenv", "shims"),
		at("brew", "bin"),
		at("system", "bin"),
		at("home", ".cargo", "bin"),
		at("home", ".local", "bin"),
		filepath.Join(node, "bin"),
		at("home", ".docker", "bin"),
		at("home", ".sdkman", "candidates", "java", "current", "bin"),
		at("project", "bin"),
		at("tools", "bin"),
		"relative/bin",
		at("missing"),
		home,
		"/tmp",
	}
	tools := Discover(Options{
		PathList:  strings.Join(entries, string(os.PathListSeparator)),
		System:    []string{at("system", "bin")},
		Home:      home,
		Protected: []string{at("project")},
	})

	wantPath := []string{
		filepath.Join(node, "bin"), at("brew", "bin"), at("system", "bin"), at("home", ".cargo", "bin"),
		at("home", ".local", "bin"), at("home", ".docker", "bin"), at("home", ".sdkman", "candidates", "java", "25", "bin"),
		at("tools", "bin"),
	}
	if !slices.Equal(tools.Path, wantPath) {
		t.Errorf("Path =\n%s\nwant\n%s", strings.Join(tools.Path, "\n"), strings.Join(wantPath, "\n"))
	}
	wantRoots := []string{
		node, at("brew"),
		at("home", ".cargo", "bin"), at("home", ".local", "bin"),
		at("home", ".local", "pipx", "venvs", "poetry"), at("home", ".docker", "bin"),
		at("apps", "Docker.app", "Contents", "Resources"), at("home", ".sdkman", "candidates", "java", "25"), at("tools"),
	}
	if want := []string{at("brew", "var")}; !slices.Equal(tools.Hidden, want) {
		t.Errorf("Hidden = %v, want %v", tools.Hidden, want)
	}
	if got, want := sorted(tools.Roots), sorted(wantRoots); !slices.Equal(got, want) {
		t.Errorf("Roots =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, secret := range []string{
		at("home", ".cargo", "credentials.toml"), at("home", ".local", "share", "app", "auth.json"), at("home", ".docker", "config.json"),
		at("project", "bin", "tool"), at("brew", "var", "postgres", "data"), at("home", ".config", "app", "token"),
	} {
		if slices.ContainsFunc(tools.Roots, func(root string) bool { return within(root, secret) }) &&
			!slices.ContainsFunc(tools.Hidden, func(hidden string) bool { return within(hidden, secret) }) {
			t.Errorf("%s is readable through %v", secret, tools.Roots)
		}
	}

	want := map[string]Folder{
		filepath.Join(node, "bin"):    {Status: Available},
		at("home", ".pyenv", "shims"): {Status: LeftOut, Reason: reasonShims},
		at("system", "bin"):           {Status: System},
		at("project", "bin"):          {Status: LeftOut, Reason: reasonProtected},
		"relative/bin":                {Status: LeftOut, Reason: reasonRelative},
		at("missing"):                 {Status: LeftOut, Reason: reasonMissing},
		home:                          {Status: LeftOut, Reason: reasonShared},
		"/tmp":                        {Status: LeftOut, Reason: reasonReserved},
		at("home", ".docker", "bin"):  {Status: Available},
		at("home", ".local", "bin"):   {Status: Available},
		at("home", ".cargo", "bin"):   {Status: Available},
		at("tools", "bin"):            {Status: Available},
		at("brew", "bin"):             {Status: Available},
		at("home", ".sdkman", "candidates", "java", "current", "bin"): {Status: Available},
	}
	if len(tools.Folders) != len(entries)-1 {
		t.Errorf("got %d folders for %d distinct entries", len(tools.Folders), len(entries)-1)
	}
	for index, folder := range tools.Folders {
		expected, ok := want[folder.Entry]
		if !ok || folder.Status != expected.Status || folder.Reason != expected.Reason {
			t.Errorf("folder %d %s = %s %q, want %s %q", index, folder.Entry, folder.Status, folder.Reason, expected.Status, expected.Reason)
		}
	}
	if tools.Folders[0].Entry != entries[0] || tools.Folders[1].Entry != entries[1] {
		t.Errorf("folders lost PATH order: %v", tools.Folders[:2])
	}
}

func TestDiscoverWithoutHomeStillRefusesTheWholeSystem(t *testing.T) {
	tools := Discover(Options{PathList: "/"})
	if len(tools.Path) != 0 || len(tools.Roots) != 0 || tools.Folders[0].Reason != reasonShared {
		t.Fatalf("the filesystem root must never be shared: %+v", tools)
	}
}

func TestDiscoverNeverWidensToTheFilesystemRootsChildren(t *testing.T) {
	d := discovery{home: "/home/user"}
	for folder, shared := range map[string]bool{
		"/": true, "/snap": true, "/opt": true, "/usr": true, "/opt/homebrew": false, "/usr/local": false,
		"/home": true, "/home/user": true, "/home/user/.cargo": true, "/home/user/.nvm/versions/node/v1": false,
	} {
		if d.shared(folder) != shared {
			t.Errorf("shared(%s) = %t, want %t", folder, !shared, shared)
		}
	}
}

func TestDiscoverGuardsProtectedPathsCreatedLater(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "tool", "bin")
	if err := os.MkdirAll(filepath.Join(root, "tool", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	tools := Discover(Options{PathList: bin, Protected: []string{filepath.Join(root, "tool", "data", "state", "later.db")}})
	if !slices.Equal(tools.Roots, []string{bin}) {
		t.Fatalf("roots = %v, want only %s: the install folder holds a protected path that doesn't exist yet", tools.Roots, bin)
	}
}

func TestDiscoverLeavesOutFoldersTheSandboxCannotShare(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	refused, accepted := filepath.Join(root, "mounted", "bin"), filepath.Join(root, "tools", "bin")
	for _, folder := range []string{refused, accepted} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := Discover(Options{
		PathList: refused + string(os.PathListSeparator) + accepted,
		Check: func(folder string) error {
			if within(filepath.Join(root, "mounted"), folder) {
				return os.ErrPermission
			}
			return nil
		},
	})
	if tools.Folders[0].Status != LeftOut || tools.Folders[0].Reason != reasonSandbox {
		t.Errorf("refused folder = %+v", tools.Folders[0])
	}
	if !slices.Equal(tools.Path, []string{accepted}) || !slices.Equal(tools.Roots, []string{filepath.Dir(accepted)}) {
		t.Errorf("Path %v, Roots %v, want only %s and its install folder", tools.Path, tools.Roots, accepted)
	}
}

func sorted(values []string) []string {
	values = slices.Clone(values)
	slices.Sort(values)
	return values
}

// hostDir is a test folder outside the temporary folders discovery leaves
// out; on Linux t.TempDir is under /tmp.
func hostDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".discover-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
