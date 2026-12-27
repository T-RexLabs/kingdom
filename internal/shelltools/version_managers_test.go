package shelltools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shimFor is a shim as the manager's rehash writes it.
func shimFor(variable, root, program string) string {
	return "#!/usr/bin/env bash\nset -e\n[ -n \"$PYENV_DEBUG\" ] && set -x\n\nprogram=\"${0##*/}\"\n\n" +
		"export " + variable + "=\"" + root + "\"\n" +
		"exec \"" + program + "\" exec \"$program\" \"$@\"\n"
}

type managerHost struct {
	t    *testing.T
	root string
}

func newManagerHost(t *testing.T) managerHost {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	return managerHost{t: t, root: root}
}

func (h managerHost) at(parts ...string) string {
	return filepath.Join(append([]string{h.root}, parts...)...)
}

func (h managerHost) write(path, data string, mode os.FileMode) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h managerHost) link(target, path string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		h.t.Fatal(err)
	}
}

func (h managerHost) mkdir(path string) {
	h.t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h managerHost) discover(protected []string, entries ...string) (Tools, []Toolchain) {
	opts := Options{PathList: strings.Join(entries, string(os.PathListSeparator)), Home: h.at("home"), Protected: protected}
	return Discover(opts), DiscoverToolchains(opts, func(string) string { return "" })
}

// A Homebrew pyenv: its program lives in a keg outside the root, and a
// version links to a Python elsewhere.
func TestVersionManagerSharesHomebrewPyenvAndLinkedVersions(t *testing.T) {
	h := newManagerHost(t)
	root := h.at("home", ".pyenv")
	keg := h.at("brew", "Cellar", "pyenv", "2.6.0")
	h.write(filepath.Join(keg, "libexec", "pyenv"), "#!/bin/sh\n", 0o755)
	h.link("../libexec/pyenv", filepath.Join(keg, "bin", "pyenv"))
	h.link("../Cellar/pyenv/2.6.0", h.at("brew", "opt", "pyenv"))
	h.write(filepath.Join(root, "shims", "python3"), shimFor("PYENV_ROOT", root, h.at("brew", "opt", "pyenv", "bin", "pyenv")), 0o755)
	h.mkdir(filepath.Join(root, "versions", "3.12.8", "bin"))
	h.mkdir(h.at("brew", "Cellar", "python", "3.13", "bin"))
	h.link(h.at("brew", "Cellar", "python", "3.13"), filepath.Join(root, "versions", "brew-3.13"))
	// A version the sharing rules refuse is skipped, not fatal.
	h.mkdir(h.at("project", "python"))
	h.link(h.at("project", "python"), filepath.Join(root, "versions", "project"))
	h.write(filepath.Join(root, "versions", "notes"), "", 0o644)

	tools, toolchains := h.discover([]string{h.at("project")}, h.at("tools", "bin"), filepath.Join(root, "shims"))
	if !slices.Contains(tools.Path, filepath.Join(root, "shims")) {
		t.Errorf("Path = %v, want the shims folder", tools.Path)
	}
	if want := (Folder{Entry: filepath.Join(root, "shims"), Status: Available}); !slices.Contains(tools.Folders, want) {
		t.Errorf("Folders = %+v", tools.Folders)
	}
	if len(toolchains) != 1 {
		t.Fatalf("toolchains = %+v", toolchains)
	}
	pyenv := toolchains[0]
	wantRoots := []string{root, keg, h.at("brew", "Cellar", "python", "3.13")}
	if pyenv.Name != "Python (pyenv)" || pyenv.Path != root || pyenv.Status != Available || pyenv.Note != noteVersions ||
		pyenv.Detail != "3.12.8, brew-3.13" || !slices.Equal(pyenv.Roots, wantRoots) || !slices.Equal(pyenv.Env, []string{"PYENV_ROOT=" + root}) ||
		!slices.Equal(pyenv.PathFolders, []string{filepath.Join(root, "shims")}) {
		t.Errorf("pyenv = %+v, want roots %v", pyenv, wantRoots)
	}
}

// rbenv's installer clones it into its root, so its program is already shared.
func TestVersionManagerSharesAnInstallerRbenvRootOnly(t *testing.T) {
	h := newManagerHost(t)
	root := h.at("home", ".rbenv")
	h.write(filepath.Join(root, "libexec", "rbenv"), "#!/bin/sh\n", 0o755)
	h.write(filepath.Join(root, "shims", "ruby"), shimFor("RBENV_ROOT", root, filepath.Join(root, "libexec", "rbenv")), 0o755)
	h.mkdir(filepath.Join(root, "versions", "3.4.1", "bin"))

	_, toolchains := h.discover(nil, filepath.Join(root, "shims"))
	if len(toolchains) != 1 || toolchains[0].Name != "Ruby (rbenv)" || toolchains[0].Detail != "3.4.1" ||
		!slices.Equal(toolchains[0].Roots, []string{root}) || !slices.Equal(toolchains[0].Env, []string{"RBENV_ROOT=" + root}) {
		t.Errorf("toolchains = %+v", toolchains)
	}
}

func TestVersionManagerLeavesOutShimsItCannotTrust(t *testing.T) {
	h := newManagerHost(t)
	// Shims naming another root, which would share a folder read from a file.
	other := h.at("home", ".pyenv-other")
	h.mkdir(filepath.Join(other, "versions"))
	h.write(h.at("home", ".pyenv", "shims", "python"), shimFor("PYENV_ROOT", other, filepath.Join(other, "libexec", "pyenv")), 0o755)
	// asdf's shims run asdf, not an rbenv-family manager.
	h.write(h.at("home", ".asdf", "shims", "node"), "#!/usr/bin/env bash\nexec asdf exec \"node\" \"$@\"\n", 0o755)
	// A manager whose root overlaps the project.
	project := h.at("project", ".goenv")
	h.write(filepath.Join(project, "shims", "go"), shimFor("GOENV_ROOT", project, filepath.Join(project, "libexec", "goenv")), 0o755)

	tools, toolchains := h.discover([]string{h.at("project")},
		h.at("home", ".pyenv", "shims"), h.at("home", ".asdf", "shims"), filepath.Join(project, "shims"))
	if len(tools.Path) != 0 || len(tools.Roots) != 0 {
		t.Errorf("shared %v %v", tools.Path, tools.Roots)
	}
	want := []Folder{
		{Entry: h.at("home", ".pyenv", "shims"), Status: LeftOut, Reason: reasonShimsRoot},
		{Entry: h.at("home", ".asdf", "shims"), Status: LeftOut, Reason: reasonShims},
		{Entry: filepath.Join(project, "shims"), Status: LeftOut, Reason: reasonProtected},
	}
	if !slices.Equal(tools.Folders, want) {
		t.Errorf("Folders = %+v\nwant %+v", tools.Folders, want)
	}
	// The recognized managers say why they are left out; asdf gets no row.
	if len(toolchains) != 2 || toolchains[0].Status != LeftOut || toolchains[0].Reason != reasonShimsRoot ||
		toolchains[1].Name != "Go (goenv)" || toolchains[1].Status != LeftOut || toolchains[1].Reason != reasonProtected ||
		len(toolchains[0].Roots)+len(toolchains[1].Roots) != 0 {
		t.Errorf("toolchains = %+v", toolchains)
	}
}

// Folders a shim or a version link names beyond the root follow the rules
// for install folders: nothing else in home, nothing directly under the
// filesystem root. A crafted shims folder can't share credentials.
func TestVersionManagerSharesNoHomeFolderBeyondItsRoot(t *testing.T) {
	h := newManagerHost(t)
	root := h.at("work", "x")
	h.write(h.at("home", ".ssh", "id_ed25519"), "secret", 0o600)
	h.write(h.at("home", ".ssh", "fake"), "#!/bin/sh\n", 0o755)
	h.write(h.at("home", ".aws", "credentials"), "secret", 0o600)
	h.mkdir(h.at("home", "miniconda3", "bin"))
	h.mkdir(h.at("home", ".local", "share", "app", "python", "bin"))
	h.write(filepath.Join(root, "shims", "python"), shimFor("PYENV_ROOT", root, h.at("home", ".ssh", "fake")), 0o755)
	h.link(h.at("home", ".aws"), filepath.Join(root, "versions", "aws"))
	h.link(h.at("home", "miniconda3"), filepath.Join(root, "versions", "conda"))
	h.link(h.at("home", ".local", "share", "app", "python"), filepath.Join(root, "versions", "app"))
	h.link(h.at("home"), filepath.Join(root, "versions", "home"))

	_, toolchains := h.discover(nil, filepath.Join(root, "shims"))
	if len(toolchains) != 1 || toolchains[0].Status != Available || !slices.Equal(toolchains[0].Roots, []string{root}) || toolchains[0].Detail != "" {
		t.Errorf("toolchains = %+v, want only the root shared", toolchains)
	}
}

// A shims folder with no shim yet names no manager.
func TestVersionManagerNeedsAShim(t *testing.T) {
	h := newManagerHost(t)
	h.mkdir(h.at("home", ".pyenv", "shims"))
	if tools, toolchains := h.discover(nil, h.at("home", ".pyenv", "shims")); len(toolchains) != 0 || tools.Folders[0].Reason != reasonShims {
		t.Errorf("folders %+v toolchains %+v", tools.Folders, toolchains)
	}
}

// A second pyenv later on PATH is left out: a command gets one PYENV_ROOT,
// and the terminal runs the first pyenv's shims.
func TestVersionManagerSharesOnlyTheFirstOfEachKind(t *testing.T) {
	h := newManagerHost(t)
	first, second := h.at("home", ".pyenv"), h.at("opt", "pyenv")
	for _, root := range []string{first, second} {
		h.write(filepath.Join(root, "shims", "python3"), shimFor("PYENV_ROOT", root, filepath.Join(root, "libexec", "pyenv")), 0o755)
	}
	tools, toolchains := h.discover(nil, filepath.Join(first, "shims"), filepath.Join(second, "shims"), filepath.Join(first, "shims"))
	shadowed := "Another pyenv comes first on PATH."
	want := []Folder{{Entry: filepath.Join(first, "shims"), Status: Available}, {Entry: filepath.Join(second, "shims"), Status: LeftOut, Reason: shadowed}}
	if !slices.Equal(tools.Folders, want) || !slices.Equal(tools.Path, []string{filepath.Join(first, "shims")}) {
		t.Errorf("Folders = %+v, Path = %v", tools.Folders, tools.Path)
	}
	if len(toolchains) != 2 || toolchains[0].Status != Available || toolchains[0].Path != first ||
		toolchains[1].Status != LeftOut || toolchains[1].Reason != shadowed || len(toolchains[1].Env) != 0 {
		t.Errorf("toolchains = %+v", toolchains)
	}
}

func TestParseShimReadsEveryManagersShim(t *testing.T) {
	h := newManagerHost(t)
	for _, test := range []struct {
		shim, variable, program string
	}{
		{shim: shimFor("PYENV_ROOT", "/r", "/opt/pyenv/bin/pyenv"), variable: "PYENV_ROOT", program: "/opt/pyenv/bin/pyenv"},
		{shim: shimFor("NODENV_ROOT", "/r", "/r/libexec/nodenv"), variable: "NODENV_ROOT", program: "/r/libexec/nodenv"},
		{shim: shimFor("GOENV_ROOT", "/r", "/usr/local/bin/goenv"), variable: "GOENV_ROOT", program: "/usr/local/bin/goenv"},
		// jenv writes its program unquoted.
		{shim: "#!/usr/bin/env bash\nexport JENV_ROOT=\"/r\"\nexec /r/libexec/jenv exec \"$program\" \"$@\"\n", variable: "JENV_ROOT", program: "/r/libexec/jenv"},
		{shim: "#!/usr/bin/env bash\nexport OTHER_ROOT=\"/r\"\nexec \"/r/x\" exec \"$program\"\n"},
		{shim: "#!/usr/bin/env bash\nexport PYENV_ROOT=\"relative\"\nexec \"/r/x\" exec \"$program\"\n"},
		{shim: "#!/usr/bin/env bash\nexport PYENV_ROOT=\"/r\"\nexec \"/r/x\" \"$program\"\n"},
	} {
		path := h.at("shim")
		h.write(path, test.shim, 0o755)
		manager, root, program, ok := parseShim(path)
		if ok != (test.variable != "") || ok && (manager.variable != test.variable || root != "/r" || program != test.program) {
			t.Errorf("parseShim(%q) = %v %q %q %v", test.shim, manager, root, program, ok)
		}
	}
}
