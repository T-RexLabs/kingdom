// Package shelltools finds the host tools that sandboxed shell commands may
// run: the folders on Kingdom's own PATH, granted read-only, in PATH order.
package shelltools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Status says whether a PATH folder reaches sandboxed commands.
type Status string

const (
	// Available folders are on the sandbox PATH and readable.
	Available Status = "available"
	// LeftOut folders are not shared; Folder.Reason says why.
	LeftOut Status = "left_out"
	// System folders are provided by the sandbox itself.
	System Status = "system"
)

// Folder is one entry of the host PATH as Kingdom saw it.
type Folder struct {
	Entry  string
	Status Status
	Reason string
}

// Tools is what sandboxed commands get from the host PATH.
type Tools struct {
	// Path lists resolved folders in host PATH order, system folders included.
	Path []string
	// Roots are the read-only grants that make Path's programs run.
	Roots []string
	// Hidden are folders inside Roots that hold state, never tools.
	Hidden []string
	// Folders describes every distinct PATH entry, in order.
	Folders []Folder
}

// Options describe the host whose PATH is read.
type Options struct {
	PathList string
	// System folders are provided by the sandbox; they keep their PATH place
	// and are neither scanned nor granted.
	System []string
	// Home is the host home folder. Inside it, only bin folders and the
	// install folders above them are granted, never a folder directly inside
	// home: such folders mix tools with credentials and application data.
	Home string
	// Protected paths, and anything overlapping them, are never granted.
	// They need not exist yet.
	Protected []string
	// Check rejects a folder the platform sandbox cannot share. Discovery
	// leaves such folders out instead of failing every command.
	Check func(folder string) error
}

const (
	reasonRelative  = "Relative folders are never searched."
	reasonMissing   = "The folder doesn't exist."
	reasonProtected = "It overlaps the project or Kingdom's own files."
	reasonShared    = "It holds your home folder or the whole system."
	reasonReserved  = "Temporary and runtime system folders are never shared."
	reasonSeparator = "Its path contains the PATH separator."
	reasonSandbox   = "The sandbox can't share it."
)

// reserved folders belong to each sandbox or to the running system.
var reserved = []string{"/proc", "/dev", "/run", "/tmp", "/private/tmp", "/var/tmp"}

// stateFolder holds an install folder's databases and logs, never its tools.
const stateFolder = "var"

// Discover reads the PATH in opts. Each shared folder goes on PATH by its
// resolved path and is granted read-only with the folders its programs
// really live in. A bin or sbin folder also grants its install folder, whose
// var folder stays hidden.
func Discover(opts Options) Tools {
	d := newDiscovery(opts)
	var tools Tools
	seen := map[string]bool{}
	for _, entry := range filepath.SplitList(opts.PathList) {
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		status, reason, resolved := d.classify(entry)
		tools.Folders = append(tools.Folders, Folder{Entry: entry, Status: status, Reason: reason})
		if status == LeftOut || slices.Contains(tools.Path, resolved) {
			continue
		}
		tools.Path = append(tools.Path, resolved)
		if status == Available {
			d.grantFolder(resolved)
		}
	}
	tools.Roots = outermost(d.roots)
	tools.Hidden = d.hidden
	return tools
}

func newDiscovery(opts Options) *discovery {
	d := &discovery{home: resolve(opts.Home), system: map[string]bool{}, managers: map[string]string{}, check: opts.Check}
	for _, path := range opts.Protected {
		if path = resolveExisting(path); path != "" {
			d.protected = append(d.protected, path)
		}
	}
	for _, path := range opts.System {
		d.system[filepath.Clean(path)] = true
		if resolved := resolve(path); resolved != "" {
			d.system[resolved] = true
		}
	}
	return d
}

type discovery struct {
	home      string
	system    map[string]bool
	protected []string
	check     func(string) error
	roots     []string
	hidden    []string
	// managers maps each shared version manager's root variable to its
	// shims folder.
	managers map[string]string
}

func (d *discovery) classify(entry string) (Status, string, string) {
	if !filepath.IsAbs(entry) {
		return LeftOut, reasonRelative, ""
	}
	if d.system[filepath.Clean(entry)] {
		return System, "", filepath.Clean(entry)
	}
	resolved := resolve(entry)
	if resolved == "" {
		return LeftOut, reasonMissing, ""
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return LeftOut, reasonMissing, ""
	}
	switch {
	case d.system[resolved]:
		return System, "", resolved
	case strings.ContainsRune(resolved, filepath.ListSeparator):
		return LeftOut, reasonSeparator, ""
	case filepath.Base(resolved) == "shims":
		// The manager's root, which holds the shims, passed these checks.
		if manager := d.versionManager(resolved); manager.Status != Available {
			return LeftOut, manager.Reason, ""
		}
		return Available, "", resolved
	case d.holdsHome(resolved):
		return LeftOut, reasonShared, ""
	case slices.ContainsFunc(reserved, func(path string) bool { return within(path, resolved) || within(resolved, path) }):
		return LeftOut, reasonReserved, ""
	case d.overlapsProtected(resolved):
		return LeftOut, reasonProtected, ""
	case d.check != nil && d.check(resolved) != nil:
		return LeftOut, reasonSandbox, ""
	}
	return Available, "", resolved
}

// grantFolder grants a PATH folder and the real folders of its programs.
func (d *discovery) grantFolder(folder string) {
	d.add(folder)
	d.widen(folder)
	entries, err := os.ReadDir(folder)
	if err != nil {
		return
	}
	for _, entry := range entries {
		program, err := filepath.EvalSymlinks(filepath.Join(folder, entry.Name()))
		if err != nil {
			continue
		}
		info, err := os.Stat(program)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		location := filepath.Dir(program)
		// Inside home only bin folders are tool folders; anything else, such
		// as an application's own folder, may hold its credentials.
		if location == folder || d.shared(location) || (d.inHome(location) && !isBin(location)) {
			continue
		}
		d.add(location)
		d.widen(location)
	}
}

// widen grants a bin folder's install folder and hides its var folder, where
// a prefix such as Homebrew's keeps databases and logs.
func (d *discovery) widen(folder string) {
	install := filepath.Dir(folder)
	if !isBin(folder) || d.shared(install) || !d.add(install) {
		return
	}
	state := filepath.Join(install, stateFolder)
	if info, err := os.Stat(state); err == nil && info.IsDir() && !slices.Contains(d.hidden, state) {
		d.hidden = append(d.hidden, state)
	}
}

func isBin(folder string) bool {
	name := filepath.Base(folder)
	return name == "bin" || name == "sbin"
}

// add grants folder and reports whether it is granted.
func (d *discovery) add(folder string) bool {
	if slices.Contains(d.roots, folder) {
		return true
	}
	if d.system[folder] || d.holdsHome(folder) || d.overlapsProtected(folder) ||
		strings.ContainsRune(folder, filepath.ListSeparator) || (d.check != nil && d.check(folder) != nil) {
		return false
	}
	d.roots = append(d.roots, folder)
	return true
}

// shared folders mix tools with other data and are granted only when they are
// themselves on PATH: the filesystem root and its direct children, home and
// its ancestors, and folders directly inside home.
func (d *discovery) shared(folder string) bool {
	parent := filepath.Dir(folder)
	return d.holdsHome(folder) || filepath.Dir(parent) == parent || (d.home != "" && samePath(parent, d.home))
}

func (d *discovery) inHome(folder string) bool { return d.home != "" && within(d.home, folder) }

func (d *discovery) holdsHome(folder string) bool {
	return filepath.Dir(folder) == folder || (d.home != "" && within(folder, d.home))
}

func (d *discovery) overlapsProtected(folder string) bool {
	return slices.ContainsFunc(d.protected, func(path string) bool { return within(path, folder) || within(folder, path) })
}

// caseInsensitive volumes are the default on macOS and Windows; comparing
// without case can only leave more out.
var caseInsensitive = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func samePath(first, second string) bool {
	if caseInsensitive {
		return strings.EqualFold(first, second)
	}
	return first == second
}

// within reports whether path is root or inside it.
func within(root, path string) bool {
	if caseInsensitive {
		root, path = strings.ToLower(root), strings.ToLower(path)
	}
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func resolve(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return resolved
}

// resolveExisting resolves the existing part of path and keeps the rest, so
// a path created later is still recognized.
func resolveExisting(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if !errors.Is(err, fs.ErrNotExist) || parent == path {
		return ""
	}
	if base := resolveExisting(parent); base != "" {
		return filepath.Join(base, filepath.Base(path))
	}
	return ""
}

// outermost drops roots that lie inside another root.
func outermost(roots []string) []string {
	var result []string
	for _, root := range roots {
		if !slices.ContainsFunc(roots, func(other string) bool { return other != root && within(other, root) }) {
			result = append(result, root)
		}
	}
	return result
}
