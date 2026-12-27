package shelltools

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Toolchain is a language toolchain installed outside PATH: its programs are
// on PATH, but they find their runtimes through a variable or a folder in
// the user's home that a sandboxed command would not otherwise see.
type Toolchain struct {
	Name string
	// Path is the folder Kingdom found, as configured.
	Path   string
	Status Status
	Reason string
	// Detail names what is used, such as rustup's default toolchain; Note
	// says what commands may not do with it.
	Detail string
	Note   string
	// Roots are the read-only grants it adds; Env the variables it sets.
	Roots []string
	Env   []string
	// PathFolders are the PATH folders whose programs need it, such as a
	// version manager's shims; a command that can't get the toolchain
	// doesn't get them either.
	PathFolders []string
	// Seed lists what each run's home needs before its commands start.
	Seed []SeedEntry
	// Agent is the Java agent jar that points a command's JVMs at its proxy.
	Agent string
}

// SeedEntry is one entry in a run's home, relative to it: a link to a host
// folder, or a file with the content Kingdom read when it started.
type SeedEntry struct {
	Path    string
	Link    string
	Content []byte
}

const (
	reasonNoJava      = "It has no bin/java."
	reasonNoToolchain = "It has no installed toolchains."

	noteRust        = "Toolchains a project pins that aren't installed are downloaded for each run; components can't be added to installed ones."
	notePython      = "Only installed Pythons are used."
	noteJavaNoAgent = "Java programs can't download: Kingdom couldn't build its proxy agent with this JDK."

	// gradleNoDaemon keeps Gradle in the command: the guardian stops what a
	// command leaves running, so a daemon would only be killed and restarted.
	gradleNoDaemon = "GRADLE_OPTS=-Dorg.gradle.daemon=false"
)

// noteJava says which JVM build tools download through a command's proxy.
// Gradle's client and daemon talk over loopback TCP, which Seatbelt refuses.
func noteJava() string {
	if runtime.GOOS == "darwin" {
		return "Maven 3.9.13 or later downloads through Kingdom; Gradle can't run in the macOS sandbox."
	}
	return "Maven 3.9.13 or later and Gradle download through Kingdom."
}

// Java names the Java toolchain, whose JVMs need Kingdom's agent to reach a
// command's proxy.
const Java = "Java (JAVA_HOME)"

// DiscoverToolchains finds the toolchains of uv, rustup, corepack, any JDK
// named by JAVA_HOME and the version managers whose shims are on PATH, from
// the environment Kingdom started with. Their
// folders follow the same rules as PATH folders. A toolchain that isn't
// installed is not listed.
func DiscoverToolchains(opts Options, getenv func(string) string) []Toolchain {
	d := newDiscovery(opts)
	var toolchains []Toolchain
	if java := getenv("JAVA_HOME"); java != "" {
		toolchains = append(toolchains, d.java(java))
	}
	rustup := getenv("RUSTUP_HOME")
	if rustup == "" && opts.Home != "" {
		rustup = filepath.Join(opts.Home, ".rustup")
	}
	if rust, ok := d.rust(rustup); ok {
		toolchains = append(toolchains, rust)
	}
	python := getenv("UV_PYTHON_INSTALL_DIR")
	switch {
	case python != "":
	case getenv("XDG_DATA_HOME") != "":
		python = filepath.Join(getenv("XDG_DATA_HOME"), "uv", "python")
	case opts.Home != "":
		python = filepath.Join(opts.Home, ".local", "share", "uv", "python")
	}
	if uv, ok := d.uv(python); ok {
		toolchains = append(toolchains, uv)
	}
	if corepack, ok := d.corepack(corepackCache(opts, getenv)); ok {
		toolchains = append(toolchains, corepack)
	}
	var seen []string
	for _, entry := range filepath.SplitList(opts.PathList) {
		shims := resolve(entry)
		if shims == "" || filepath.Base(shims) != "shims" || slices.ContainsFunc(seen, func(path string) bool { return samePath(path, shims) }) {
			continue
		}
		seen = append(seen, shims)
		if manager := d.versionManager(shims); manager.Name != "" {
			toolchains = append(toolchains, manager)
		}
	}
	return toolchains
}

// java shares the JDK and names it in JAVA_HOME, which Java's launchers and
// build tools such as Maven and Gradle read.
func (d *discovery) java(path string) Toolchain {
	toolchain := Toolchain{Name: Java, Path: path}
	status, reason, resolved := d.classify(path)
	if status == Available && !executable(filepath.Join(resolved, "bin", "java")) {
		status, reason = LeftOut, reasonNoJava
	}
	toolchain.Status, toolchain.Reason = status, reason
	if status == Available {
		toolchain.Roots = []string{resolved}
		toolchain.Env = []string{"JAVA_HOME=" + resolved, gradleNoDaemon}
	}
	return toolchain
}

// AddJavaAgent shares the agent jar that Kingdom built for an available Java
// toolchain, or says why its programs can't download.
func (t *Toolchain) AddJavaAgent(jar string, err error) {
	if err != nil {
		t.Note = noteJavaNoAgent
		return
	}
	t.Roots = append(t.Roots, filepath.Dir(jar))
	t.Agent = jar
	t.Note = noteJava()
}

// rust shares rustup's installed toolchains. rustup's proxies look in
// $HOME/.rustup, so each run's home gets the host's settings and a link to
// each toolchain; a toolchain a project pins that isn't installed downloads
// into the run's home, never the host's.
func (d *discovery) rust(rustup string) (Toolchain, bool) {
	entries, err := os.ReadDir(filepath.Join(rustup, "toolchains"))
	if rustup == "" || err != nil {
		return Toolchain{}, false
	}
	toolchain := Toolchain{Name: "Rust (rustup)", Path: rustup, Status: LeftOut, Reason: reasonNoToolchain}
	refused := ""
	var granted []string
	for _, entry := range entries {
		status, reason, resolved := d.classify(filepath.Join(rustup, "toolchains", entry.Name()))
		if status != Available {
			// A stray file or a broken link is no toolchain; a folder the
			// sharing rules refuse is the reason to show.
			if reason != reasonMissing && refused == "" {
				refused = reason
			}
			continue
		}
		granted = append(granted, entry.Name())
		toolchain.Roots = append(toolchain.Roots, resolved)
		toolchain.Seed = append(toolchain.Seed, SeedEntry{Path: filepath.Join(".rustup", "toolchains", entry.Name()), Link: resolved})
	}
	if len(granted) == 0 {
		if refused != "" {
			toolchain.Reason = refused
		}
		return Toolchain{Name: toolchain.Name, Path: toolchain.Path, Status: LeftOut, Reason: toolchain.Reason}, true
	}
	toolchain.Status, toolchain.Reason, toolchain.Note = Available, "", noteRust
	if settings, err := os.ReadFile(filepath.Join(rustup, "settings.toml")); err == nil {
		toolchain.Seed = append(toolchain.Seed, SeedEntry{Path: filepath.Join(".rustup", "settings.toml"), Content: settings})
		if name := rustupDefault(string(settings)); slices.Contains(granted, name) {
			toolchain.Detail = name
		}
	}
	return toolchain, true
}

// uv shares the Pythons uv installed. Commands may not download others.
func (d *discovery) uv(path string) (Toolchain, bool) {
	if info, err := os.Stat(path); path == "" || err != nil || !info.IsDir() {
		return Toolchain{}, false
	}
	toolchain := Toolchain{Name: "Python (uv)", Path: path}
	status, reason, resolved := d.classify(path)
	toolchain.Status, toolchain.Reason = status, reason
	if status == Available {
		toolchain.Roots = []string{resolved}
		toolchain.Env = []string{"UV_PYTHON_INSTALL_DIR=" + resolved, "UV_PYTHON_DOWNLOADS=never"}
		toolchain.Note = notePython
	}
	return toolchain, true
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// rustupDefault reads default_toolchain from rustup's settings.toml.
func rustupDefault(settings string) string {
	for line := range strings.SplitSeq(settings, "\n") {
		key, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(key) == "default_toolchain" {
			return strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return ""
}
