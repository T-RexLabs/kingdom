package shelltools

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Version managers of the rbenv family put a shims folder on PATH. Every shim
// names the manager's root and runs the manager, which picks the version a
// project pins from the root's versions folder:
//
//	export PYENV_ROOT="/home/me/.pyenv"
//	exec "/home/me/.pyenv/libexec/pyenv" exec "$program" "$@"
type shimManager struct{ variable, name, language string }

var versionManagers = []shimManager{
	{"PYENV_ROOT", "pyenv", "Python"},
	{"RBENV_ROOT", "rbenv", "Ruby"},
	{"NODENV_ROOT", "nodenv", "Node.js"},
	{"GOENV_ROOT", "goenv", "Go"},
	{"JENV_ROOT", "jenv", "Java"},
}

const (
	reasonShims     = "Only pyenv, rbenv, nodenv, goenv and jenv shims are supported."
	reasonShimsRoot = "Its shims belong to another folder."
	// reasonShadowed takes the manager's name.
	reasonShadowed = "Another %s comes first on PATH."

	noteVersions = "Only installed versions are used."

	// shimLimit bounds the shim read; shims are a few hundred bytes.
	shimLimit = 4096
)

// versionManager shares the manager whose shims folder is on PATH: the
// manager's root, whole, since it holds only the manager, its plugins, shims
// and installed versions; the folders that linked versions really live in;
// and the manager's own install folder when it lies outside the root. A
// shims folder is a manager's only when its shims name the folder around it,
// and the folders beyond the root follow the rules for install folders, so
// no path read from a file is shared on its own. Only the first manager
// of each kind on PATH is shared, as a command gets one root variable per
// manager; a later one is left out. Name is empty when the shims belong to
// no supported manager. Callers ask in PATH order.
func (d *discovery) versionManager(shims string) Toolchain {
	manager, root, program, ok := readShim(shims)
	if !ok {
		return Toolchain{Status: LeftOut, Reason: reasonShims}
	}
	toolchain := Toolchain{Name: manager.language + " (" + manager.name + ")", Path: root}
	resolved := resolve(root)
	if resolved == "" || !samePath(resolved, filepath.Dir(shims)) {
		toolchain.Status, toolchain.Reason = LeftOut, reasonShimsRoot
		return toolchain
	}
	status, reason, _ := d.classify(resolved)
	if status != Available {
		toolchain.Status, toolchain.Reason = LeftOut, reason
		return toolchain
	}
	if first, found := d.managers[manager.variable]; found && !samePath(first, shims) {
		toolchain.Status, toolchain.Reason = LeftOut, fmt.Sprintf(reasonShadowed, manager.name)
		return toolchain
	}
	d.managers[manager.variable] = shims
	toolchain.Status, toolchain.Note = Available, noteVersions
	toolchain.Roots = []string{resolved}
	toolchain.Env = []string{manager.variable + "=" + resolved}
	toolchain.PathFolders = []string{shims}
	if install := d.managerInstall(program, resolved); install != "" {
		toolchain.Roots = append(toolchain.Roots, install)
	}
	var versions []string
	entries, _ := os.ReadDir(filepath.Join(resolved, "versions"))
	for _, entry := range entries {
		version := resolve(filepath.Join(resolved, "versions", entry.Name()))
		if info, err := os.Stat(version); version == "" || err != nil || !info.IsDir() {
			continue
		}
		if !within(resolved, version) {
			// A version linked from elsewhere, such as a Homebrew Python.
			if !d.installFolder(version) {
				continue
			}
			toolchain.Roots = append(toolchain.Roots, version)
		}
		versions = append(versions, entry.Name())
	}
	toolchain.Detail = strings.Join(versions, ", ")
	return toolchain
}

// managerInstall is the folder that the manager's program really lives in,
// with the install folder around a bin or libexec folder (a Homebrew keg),
// when it is outside root and may be shared.
func (d *discovery) managerInstall(program, root string) string {
	program = resolve(program)
	if program == "" || within(root, program) {
		return ""
	}
	location := filepath.Dir(program)
	if name := filepath.Base(location); (name == "bin" || name == "libexec") && d.installFolder(filepath.Dir(location)) {
		return filepath.Dir(location)
	}
	if d.installFolder(location) {
		return location
	}
	return ""
}

// installFolder reports whether a resolved folder named by a manager's shims
// or its versions may be shared outside the manager's root: never inside
// home, where it may sit beside credentials, nor a folder directly inside
// the filesystem root.
func (d *discovery) installFolder(folder string) bool {
	status, _, _ := d.classify(folder)
	return status == Available && !d.inHome(folder) && !d.shared(folder)
}

// readShim reads the first shim in a shims folder for the manager's root
// variable and the program it runs.
func readShim(shims string) (manager shimManager, root, program string, ok bool) {
	entries, err := os.ReadDir(shims)
	if err != nil {
		return manager, "", "", false
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			return parseShim(filepath.Join(shims, entry.Name()))
		}
	}
	return manager, "", "", false
}

func parseShim(path string) (manager shimManager, root, program string, ok bool) {
	file, err := os.Open(path)
	if err != nil {
		return manager, "", "", false
	}
	defer file.Close()
	known := false
	lines := bufio.NewScanner(io.LimitReader(file, shimLimit))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if assignment, found := strings.CutPrefix(line, "export "); found && !known {
			name, value, _ := strings.Cut(assignment, "=")
			for _, candidate := range versionManagers {
				if name == candidate.variable {
					manager, root, known = candidate, strings.Trim(value, `"`), true
				}
			}
			continue
		}
		if command, found := strings.CutPrefix(line, "exec "); found && known {
			program = shimProgram(command)
			break
		}
	}
	if !known || !filepath.IsAbs(root) || filepath.Clean(root) != root || !filepath.IsAbs(program) {
		return manager, "", "", false
	}
	return manager, root, program, true
}

// shimProgram is the manager program in a shim's exec line, which runs the
// manager's exec command: `"<program>" exec "$program" "$@"`.
func shimProgram(command string) string {
	var program, rest string
	if quoted, found := strings.CutPrefix(command, `"`); found {
		program, rest, _ = strings.Cut(quoted, `"`)
	} else {
		program, rest, _ = strings.Cut(command, " ")
		rest = " " + rest
	}
	if !strings.HasPrefix(rest, " exec ") {
		return ""
	}
	return program
}
