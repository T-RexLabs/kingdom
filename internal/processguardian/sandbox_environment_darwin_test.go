package processguardian

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSeatbeltEnvironmentBuildsPrivatePathsAndFiltersHostValues(t *testing.T) {
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	environment, err := seatbeltEnvironment([]string{
		"PATH=/untrusted", "HOME=/host", "OPENAI_API_KEY=secret", "HTTPS_PROXY=http://host", "TERM=xterm", "LANGUAGE=en",
	}, []string{"/toolchain/bin", "/usr/bin", "/opt/tools/bin"}, scratch, home)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"TERM=xterm", "LANGUAGE=en", "HOME=" + home, "TMPDIR=" + scratch,
		"XDG_CACHE_HOME=" + home + "/.cache", "XDG_DATA_HOME=" + home + "/.local/share", "XDG_RUNTIME_DIR=" + home + "/.runtime",
	} {
		if !slices.Contains(environment, want) {
			t.Errorf("missing Seatbelt environment entry %q", want)
		}
	}
	if want := "PATH=/toolchain/bin:/usr/bin:/opt/tools/bin:/bin:/usr/sbin:/sbin"; !slices.Contains(environment, want) {
		t.Errorf("Seatbelt PATH must keep the given order, then add the missing system folders: want %q in %q", want, environment)
	}
	for _, rejected := range []string{"PATH=/untrusted", "HOME=/host", "OPENAI_API_KEY=secret", "HTTPS_PROXY=http://host"} {
		if slices.Contains(environment, rejected) {
			t.Errorf("Seatbelt inherited a host environment entry %q", rejected)
		}
	}
}

// Every variable the macOS sandbox sets is one a command may not declare.
func TestSandboxSetsVariableCoversSeatbelt(t *testing.T) {
	env, err := seatbeltEnvironment(nil, nil, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range append(env, "HTTPS_PROXY=x", "https_proxy=x") {
		name, _, _ := strings.Cut(entry, "=")
		if !SandboxSetsVariable(name) {
			t.Errorf("the sandbox sets %s, but SandboxSetsVariable does not know it", name)
		}
	}
}
