package shelltools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDiscoverToolchainsFindsJavaRustAndUvPythons(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	home := at("home")
	mkdir := func(path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		mkdir(filepath.Dir(path))
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	// SDKMAN's current link names the JDK.
	write(at("home", ".sdkman", "candidates", "java", "25-tem", "bin", "java"), "#!/bin/sh\n", 0o755)
	if err := os.Symlink("25-tem", at("home", ".sdkman", "candidates", "java", "current")); err != nil {
		t.Fatal(err)
	}
	// rustup's default home, one real toolchain and one linked from elsewhere.
	write(at("home", ".rustup", "settings.toml"), "version = \"12\"\ndefault_toolchain = \"stable-aarch64-apple-darwin\"\n", 0o644)
	mkdir(at("home", ".rustup", "toolchains", "stable-aarch64-apple-darwin", "bin"))
	mkdir(at("custom-rust", "bin"))
	if err := os.Symlink(at("custom-rust"), at("home", ".rustup", "toolchains", "custom")); err != nil {
		t.Fatal(err)
	}
	// uv's default Python folder.
	mkdir(at("home", ".local", "share", "uv", "python", "cpython-3.14.0-macos-aarch64-none", "bin"))

	env := map[string]string{"JAVA_HOME": at("home", ".sdkman", "candidates", "java", "current")}
	toolchains := DiscoverToolchains(Options{Home: home}, func(name string) string { return env[name] })
	if len(toolchains) != 3 {
		t.Fatalf("toolchains = %+v", toolchains)
	}
	java, rust, python := toolchains[0], toolchains[1], toolchains[2]
	jdk := at("home", ".sdkman", "candidates", "java", "25-tem")
	if java.Status != Available || !slices.Equal(java.Roots, []string{jdk}) || !slices.Equal(java.Env, []string{"JAVA_HOME=" + jdk, gradleNoDaemon}) {
		t.Errorf("java = %+v", java)
	}
	stable := at("home", ".rustup", "toolchains", "stable-aarch64-apple-darwin")
	if rust.Status != Available || rust.Detail != "stable-aarch64-apple-darwin" || len(rust.Env) != 0 ||
		!slices.Equal(sorted(rust.Roots), sorted([]string{stable, at("custom-rust")})) {
		t.Errorf("rust = %+v", rust)
	}
	wantSeed := []SeedEntry{
		{Path: filepath.Join(".rustup", "toolchains", "custom"), Link: at("custom-rust")},
		{Path: filepath.Join(".rustup", "toolchains", "stable-aarch64-apple-darwin"), Link: stable},
		{Path: filepath.Join(".rustup", "settings.toml"), Content: []byte("version = \"12\"\ndefault_toolchain = \"stable-aarch64-apple-darwin\"\n")},
	}
	if !slices.EqualFunc(rust.Seed, wantSeed, func(got, want SeedEntry) bool {
		return got.Path == want.Path && got.Link == want.Link && string(got.Content) == string(want.Content)
	}) {
		t.Errorf("rust seed = %+v, want %+v", rust.Seed, wantSeed)
	}
	if slices.ContainsFunc(rust.Roots, func(root string) bool { return root == at("home", ".rustup") }) {
		t.Error("rustup's home folder itself must not be shared")
	}
	pythons := at("home", ".local", "share", "uv", "python")
	if python.Status != Available || !slices.Equal(python.Env, []string{"UV_PYTHON_INSTALL_DIR=" + pythons, "UV_PYTHON_DOWNLOADS=never"}) {
		t.Errorf("python = %+v", python)
	}
}

func TestDiscoverToolchainsReadsUvFolderFromItsSettings(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"install dir", map[string]string{"UV_PYTHON_INSTALL_DIR": filepath.Join(root, "pythons")}, filepath.Join(root, "pythons")},
		{"data home", map[string]string{"XDG_DATA_HOME": filepath.Join(root, "data")}, filepath.Join(root, "data", "uv", "python")},
	} {
		if err := os.MkdirAll(test.want, 0o755); err != nil {
			t.Fatal(err)
		}
		toolchains := DiscoverToolchains(Options{Home: filepath.Join(root, "home")}, func(name string) string { return test.env[name] })
		if len(toolchains) != 1 || toolchains[0].Name != "Python" || !slices.Equal(toolchains[0].Roots, []string{test.want}) {
			t.Errorf("%s: toolchains = %+v", test.name, toolchains)
		}
	}
}

func TestDiscoverToolchainsLeavesOutWhatCannotBeShared(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	jdk := filepath.Join(root, "jdk")
	if err := os.MkdirAll(filepath.Join(home, ".rustup", "toolchains"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(jdk, 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"JAVA_HOME": jdk, "UV_PYTHON_INSTALL_DIR": filepath.Join(root, "project", "pythons")}
	if err := os.MkdirAll(env["UV_PYTHON_INSTALL_DIR"], 0o755); err != nil {
		t.Fatal(err)
	}
	toolchains := DiscoverToolchains(Options{Home: home, Protected: []string{filepath.Join(root, "project")}}, func(name string) string { return env[name] })
	want := map[string]string{"Java": reasonNoJava, "Rust": reasonNoToolchain, "Python": reasonProtected}
	if len(toolchains) != len(want) {
		t.Fatalf("toolchains = %+v", toolchains)
	}
	for _, toolchain := range toolchains {
		if toolchain.Status != LeftOut || toolchain.Reason != want[toolchain.Name] || len(toolchain.Roots)+len(toolchain.Env)+len(toolchain.Seed) != 0 {
			t.Errorf("%s = %+v, want left out: %s", toolchain.Name, toolchain, want[toolchain.Name])
		}
	}
	// A stray file under toolchains is no toolchain, not a refused folder.
	if err := os.WriteFile(filepath.Join(home, ".rustup", "toolchains", "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rust := DiscoverToolchains(Options{Home: home}, func(string) string { return "" }); len(rust) != 1 || rust[0].Reason != reasonNoToolchain {
		t.Errorf("rust with a stray file = %+v, want %q", rust, reasonNoToolchain)
	}
	if missing := DiscoverToolchains(Options{Home: filepath.Join(root, "nobody")}, func(string) string { return "" }); len(missing) != 0 {
		t.Errorf("toolchains that aren't installed are listed: %+v", missing)
	}
}

func TestDiscoverToolchainsNamesOnlyAGrantedDefault(t *testing.T) {
	root, err := filepath.EvalSymlinks(hostDir(t))
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".rustup", "toolchains", "1.89.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".rustup", "settings.toml"), []byte("default_toolchain = \"stable\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	toolchains := DiscoverToolchains(Options{Home: home}, func(string) string { return "" })
	if len(toolchains) != 1 || toolchains[0].Status != Available || toolchains[0].Detail != "" || toolchains[0].Note == "" {
		t.Fatalf("rust = %+v, want available with no default named: stable isn't installed", toolchains)
	}
}

func TestJavaAgentIsSharedOrExplained(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "java-agent", "agent.jar")
	java := Toolchain{Name: "Java", Status: Available, Roots: []string{"/jdk"}}
	java.AddJavaAgent(jar, nil)
	if java.Agent != jar || !slices.Equal(java.Roots, []string{"/jdk", filepath.Dir(jar)}) || java.Note != noteJava() {
		t.Errorf("java with an agent = %+v", java)
	}
	failed := Toolchain{Name: "Java", Status: Available, Roots: []string{"/jdk"}}
	failed.AddJavaAgent("", errors.New("no javac"))
	if failed.Agent != "" || len(failed.Roots) != 1 || failed.Note != noteJavaNoAgent {
		t.Errorf("java without an agent = %+v", failed)
	}
	leftOut := Toolchain{Name: "Java", Status: LeftOut, Reason: reasonNoJava}
	leftOut.AddJavaAgent(jar, nil)
	if leftOut.Agent != "" || len(leftOut.Roots) != 0 || leftOut.Note != "" {
		t.Errorf("a left-out Java got an agent: %+v", leftOut)
	}
}
