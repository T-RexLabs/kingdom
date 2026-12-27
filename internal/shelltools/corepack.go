package shelltools

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	reasonNoVersions = "It has no installed versions."

	noteCorepack = "Versions a project pins that aren't installed are downloaded for each run."
)

// corepackCache is the folder corepack keeps package manager versions in,
// found the way corepack finds it.
func corepackCache(opts Options, getenv func(string) string) string {
	switch {
	case getenv("COREPACK_HOME") != "":
		return getenv("COREPACK_HOME")
	case getenv("XDG_CACHE_HOME") != "":
		return filepath.Join(getenv("XDG_CACHE_HOME"), "node", "corepack")
	case opts.Home != "":
		return filepath.Join(opts.Home, ".cache", "node", "corepack")
	}
	return ""
}

// corepackHome is where corepack looks in a command: the run home's cache.
var corepackHome = filepath.Join(".cache", "node", "corepack")

// lastKnownGood names the versions corepack uses where no project pins one.
const lastKnownGood = "lastKnownGood.json"

// corepack shares the pnpm and Yarn versions corepack installed. In a command
// corepack looks in the run home's cache, so each run's home gets a link to
// each installed version and a copy of the host's default versions, which
// corepack rewrites; a version a project pins that isn't installed downloads
// into the run's home, never into the host's cache.
func (d *discovery) corepack(cache string) (Toolchain, bool) {
	if cache == "" {
		return Toolchain{}, false
	}
	managers, err := os.ReadDir(filepath.Join(cache, "v1"))
	if err != nil {
		return Toolchain{}, false
	}
	toolchain := Toolchain{Name: "pnpm and Yarn (corepack)", Path: cache}
	refused := ""
	var installed []string
	for _, manager := range managers {
		if !manager.IsDir() {
			continue
		}
		versions, err := os.ReadDir(filepath.Join(cache, "v1", manager.Name()))
		if err != nil {
			continue
		}
		var names []string
		for _, version := range versions {
			relative := filepath.Join("v1", manager.Name(), version.Name())
			status, reason, resolved := d.classify(filepath.Join(cache, relative))
			if status != Available {
				// A stray file is no version; a folder the sharing rules
				// refuse is the reason to show.
				if reason != reasonMissing && refused == "" {
					refused = reason
				}
				continue
			}
			names = append(names, version.Name())
			toolchain.Roots = append(toolchain.Roots, resolved)
			toolchain.Seed = append(toolchain.Seed, SeedEntry{Path: filepath.Join(corepackHome, relative), Link: resolved})
		}
		if len(names) > 0 {
			installed = append(installed, manager.Name()+" "+strings.Join(names, ", "))
		}
	}
	if len(installed) == 0 {
		toolchain.Status, toolchain.Reason = LeftOut, reasonNoVersions
		if refused != "" {
			toolchain.Reason = refused
		}
		return Toolchain{Name: toolchain.Name, Path: cache, Status: toolchain.Status, Reason: toolchain.Reason}, true
	}
	if defaults, err := os.ReadFile(filepath.Join(cache, lastKnownGood)); err == nil {
		toolchain.Seed = append(toolchain.Seed, SeedEntry{Path: filepath.Join(corepackHome, lastKnownGood), Content: defaults})
	}
	toolchain.Status, toolchain.Detail, toolchain.Note = Available, strings.Join(installed, "; "), noteCorepack
	return toolchain, true
}
