// Package shelltools finds the host tools that sandboxed shell commands may
// run: the folders on Kingdom's own PATH, granted read-only, in PATH order.
package shelltools

import (
	"os"
	"path/filepath"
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
	// Folders describes every distinct PATH entry, in order.
	Folders []Folder
}

// Options describe the host whose PATH is read.
type Options struct {
	PathList string
	// System folders are provided by the sandbox; they keep their PATH place
	// and are neither scanned nor granted.
	System []string
	// Home is the host home folder. Neither it nor any folder directly inside
	// it is granted unless it is itself on PATH, because such folders mix
	// tools with credentials and application data.
	Home string
	// Protected paths, and anything overlapping them, are never granted.
	Protected []string
}

const (
	reasonRelative  = "Relative folders are never searched."
	reasonMissing   = "The folder doesn't exist."
	reasonShims     = "Version manager shims aren't supported yet."
	reasonProtected = "It overlaps the project or Kingdom's own files."
	reasonShared    = "It holds your home folder or the whole system."
	reasonReserved  = "Temporary and runtime system folders are never shared."
)

// reserved folders belong to each sandbox or to the running system.
var reserved = []string{"/proc", "/dev", "/run", "/tmp", "/private/tmp", "/var/tmp"}

// Discover reads the PATH in opts. A folder is shared with its resolved path
// on PATH; the folder, the folder each of its programs really lives in, and
// for a bin or sbin folder its parent install folder are granted read-only.
func Discover(opts Options) Tools {
	d := discovery{home: resolve(opts.Home), system: map[string]bool{}}
	for _, path := range opts.Protected {
		if path = resolve(path); path != "" {
			d.protected = append(d.protected, path)
		}
	}
	for _, path := range opts.System {
		d.system[filepath.Clean(path)] = true
		if resolved := resolve(path); resolved != "" {
			d.system[resolved] = true
		}
	}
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
	return tools
}

type discovery struct {
	home      string
	system    map[string]bool
	protected []string
	roots     []string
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
	case filepath.Base(resolved) == "shims":
		return LeftOut, reasonShims, ""
	case d.holdsHome(resolved):
		return LeftOut, reasonShared, ""
	case slices.ContainsFunc(reserved, func(path string) bool { return within(path, resolved) || within(resolved, path) }):
		return LeftOut, reasonReserved, ""
	case d.overlapsProtected(resolved):
		return LeftOut, reasonProtected, ""
	}
	return Available, "", resolved
}

// grantFolder grants a PATH folder and the real folders of its programs.
func (d *discovery) grantFolder(folder string) {
	d.grant(folder)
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
		if location := filepath.Dir(program); location != folder && !d.shared(location) {
			d.grant(location)
		}
	}
}

// grant adds folder and, for a bin or sbin folder, its install folder.
func (d *discovery) grant(folder string) {
	d.add(folder)
	if name := filepath.Base(folder); name == "bin" || name == "sbin" {
		if install := filepath.Dir(folder); !d.shared(install) {
			d.add(install)
		}
	}
}

func (d *discovery) add(folder string) {
	if d.system[folder] || d.holdsHome(folder) || d.overlapsProtected(folder) || slices.Contains(d.roots, folder) {
		return
	}
	d.roots = append(d.roots, folder)
}

// shared folders mix tools with other data and are only granted when they
// are themselves on PATH.
func (d *discovery) shared(folder string) bool {
	return d.holdsHome(folder) || folder == "/usr" || (d.home != "" && filepath.Dir(folder) == d.home)
}

func (d *discovery) holdsHome(folder string) bool {
	return filepath.Dir(folder) == folder || (d.home != "" && within(folder, d.home))
}

func (d *discovery) overlapsProtected(folder string) bool {
	return slices.ContainsFunc(d.protected, func(path string) bool { return within(path, folder) || within(folder, path) })
}

// within reports whether path is root or inside it.
func within(root, path string) bool {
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
