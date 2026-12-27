package shelltools

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestCorepackLinksItsInstalledVersionsIntoEachRunsHome(t *testing.T) {
	h := newManagerHost(t)
	cache := h.at("home", ".cache", "node", "corepack")
	h.mkdir(filepath.Join(cache, "v1", "pnpm", "10.12.1", "bin"))
	h.mkdir(filepath.Join(cache, "v1", "yarn", "1.22.22", "bin"))
	// A version linked from elsewhere, a stray file, and the host's defaults.
	h.mkdir(h.at("store", "pnpm-12.3.4", "bin"))
	h.link(h.at("store", "pnpm-12.3.4"), filepath.Join(cache, "v1", "pnpm", "12.3.4"))
	h.write(filepath.Join(cache, "v1", "pnpm", "notes"), "", 0o644)
	h.write(filepath.Join(cache, "lastKnownGood.json"), `{"pnpm":"12.3.4"}`, 0o644)

	_, toolchains := h.discover(nil)
	if len(toolchains) != 1 {
		t.Fatalf("toolchains = %+v", toolchains)
	}
	corepack := toolchains[0]
	wantRoots := []string{filepath.Join(cache, "v1", "pnpm", "10.12.1"), h.at("store", "pnpm-12.3.4"), filepath.Join(cache, "v1", "yarn", "1.22.22")}
	wantSeed := []SeedEntry{
		{Path: filepath.Join(".cache", "node", "corepack", "v1", "pnpm", "10.12.1"), Link: wantRoots[0]},
		{Path: filepath.Join(".cache", "node", "corepack", "v1", "pnpm", "12.3.4"), Link: wantRoots[1]},
		{Path: filepath.Join(".cache", "node", "corepack", "v1", "yarn", "1.22.22"), Link: wantRoots[2]},
		// A copy: corepack rewrites it when it activates another version.
		{Path: filepath.Join(".cache", "node", "corepack", "lastKnownGood.json"), Content: []byte(`{"pnpm":"12.3.4"}`)},
	}
	if corepack.Name != "pnpm and Yarn (corepack)" || corepack.Path != cache || corepack.Status != Available ||
		corepack.Detail != "pnpm 10.12.1, 12.3.4; yarn 1.22.22" || corepack.Note != noteCorepack || len(corepack.Env) != 0 ||
		!slices.Equal(corepack.Roots, wantRoots) || !slices.EqualFunc(corepack.Seed, wantSeed, func(a, b SeedEntry) bool {
		return a.Path == b.Path && a.Link == b.Link && string(a.Content) == string(b.Content)
	}) {
		t.Errorf("corepack = %+v\nwant roots %v seed %v", corepack, wantRoots, wantSeed)
	}
}

func TestCorepackCacheIsFoundTheWayCorepackFindsIt(t *testing.T) {
	opts := Options{Home: "/home/ada"}
	for _, test := range []struct {
		env  map[string]string
		want string
	}{
		{env: map[string]string{"COREPACK_HOME": "/opt/corepack", "XDG_CACHE_HOME": "/cache"}, want: "/opt/corepack"},
		{env: map[string]string{"XDG_CACHE_HOME": "/cache"}, want: "/cache/node/corepack"},
		{env: map[string]string{}, want: "/home/ada/.cache/node/corepack"},
	} {
		if got := corepackCache(opts, func(name string) string { return test.env[name] }); got != test.want {
			t.Errorf("corepackCache(%v) = %q, want %q", test.env, got, test.want)
		}
	}
}

func TestCorepackWithoutUsableVersionsSaysWhy(t *testing.T) {
	h := newManagerHost(t)
	cache := h.at("home", ".cache", "node", "corepack")
	h.mkdir(filepath.Join(cache, "v1", "pnpm"))
	if _, toolchains := h.discover(nil); len(toolchains) != 1 || toolchains[0].Status != LeftOut || toolchains[0].Reason != reasonNoVersions {
		t.Errorf("empty cache: %+v", toolchains)
	}
	h.mkdir(h.at("project", "pnpm"))
	h.link(h.at("project", "pnpm"), filepath.Join(cache, "v1", "pnpm", "10.0.0"))
	if _, toolchains := h.discover([]string{h.at("project")}); len(toolchains) != 1 || toolchains[0].Reason != reasonProtected || len(toolchains[0].Roots)+len(toolchains[0].Seed) != 0 {
		t.Errorf("refused version: %+v", toolchains)
	}
	other := newManagerHost(t)
	if _, toolchains := other.discover(nil); len(toolchains) != 0 {
		t.Errorf("no cache: %+v", toolchains)
	}
}
