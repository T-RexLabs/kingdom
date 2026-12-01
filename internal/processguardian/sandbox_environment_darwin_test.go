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
	environment, err := seatbeltEnvironment([]string{
		"PATH=/untrusted", "HOME=/host", "OPENAI_API_KEY=secret", "HTTPS_PROXY=http://host", "TERM=xterm", "LANGUAGE=en",
	}, []string{"/toolchain"}, scratch)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TERM=xterm", "LANGUAGE=en", "HOME=" + filepath.Join(scratch, "home"), "TMPDIR=" + filepath.Join(scratch, "tmp")} {
		if !slices.Contains(environment, want) {
			t.Errorf("missing Seatbelt environment entry %q", want)
		}
	}
	if !slices.ContainsFunc(environment, func(entry string) bool { return strings.HasPrefix(entry, "PATH=/toolchain/bin:/toolchain:") }) {
		t.Error("Seatbelt PATH omitted the allowed toolchain")
	}
	for _, rejected := range []string{"PATH=/untrusted", "HOME=/host", "OPENAI_API_KEY=secret", "HTTPS_PROXY=http://host"} {
		if slices.Contains(environment, rejected) {
			t.Errorf("Seatbelt inherited a host environment entry %q", rejected)
		}
	}
}
