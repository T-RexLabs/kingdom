package browserinstall

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// MissingLibrariesError names the system libraries the browser needs that
// this Linux system lacks, and the command that installs them when the
// distribution is known.
type MissingLibrariesError struct {
	Libraries []string
	Command   string
}

func (e *MissingLibrariesError) Error() string {
	message := "the browser needs system libraries that are missing: " + strings.Join(e.Libraries, ", ") + "."
	if e.Command == "" {
		return message + " Install them with the system's package manager."
	}
	return message + " Install them with: " + e.Command
}

// CheckLibraries reports a *MissingLibrariesError when the dynamic loader
// cannot find a library the installed browser needs. Chrome for Testing ships
// its own copies of everything else, so only Linux can lack one.
func CheckLibraries(ctx context.Context, executable string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	output, err := run(ctx, "ldd", executable)
	missing := missingLibraries(output)
	if len(missing) == 0 {
		if err != nil {
			return fmt.Errorf("check the browser's system libraries: %w", err)
		}
		return nil
	}
	osRelease := readOptional("/etc/os-release")
	if osRelease == "" {
		osRelease = readOptional("/usr/lib/os-release")
	}
	available := func(packages []string) map[string]bool {
		output, _ := run(ctx, "apt-cache", append([]string{"policy"}, packages...)...)
		return aptInstallable(output)
	}
	rpmDeps := readOptional(filepath.Join(filepath.Dir(executable), "rpm.deps"))
	return &MissingLibrariesError{Libraries: missing, Command: installCommand(osRelease, rpmDeps, missing, available)}
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Env = []string{"LANG=C", "PATH=/usr/bin:/bin"}
	output, err := command.Output()
	return string(output), err
}

// missingLibraries returns the sorted libraries ldd could not find.
func missingLibraries(lddOutput string) []string {
	var missing []string
	for line := range strings.Lines(lddOutput) {
		library, location, ok := strings.Cut(strings.TrimSpace(line), " => ")
		if ok && strings.TrimSpace(location) == "not found" && !slices.Contains(missing, library) {
			missing = append(missing, library)
		}
	}
	slices.Sort(missing)
	return missing
}

// debianPackages names the package of every library chrome-headless-shell
// and its NSS libraries load from the system. Where Debian's 64-bit time
// transition renamed a package, the new name comes first; the system decides
// which one it has.
var debianPackages = map[string][]string{
	"libX11.so.6":         {"libx11-6"},
	"libXcomposite.so.1":  {"libxcomposite1"},
	"libXdamage.so.1":     {"libxdamage1"},
	"libXext.so.6":        {"libxext6"},
	"libXfixes.so.3":      {"libxfixes3"},
	"libXrandr.so.2":      {"libxrandr2"},
	"libasound.so.2":      {"libasound2t64", "libasound2"},
	"libatk-1.0.so.0":     {"libatk1.0-0t64", "libatk1.0-0"},
	"libatspi.so.0":       {"libatspi2.0-0t64", "libatspi2.0-0"},
	"libdbus-1.so.3":      {"libdbus-1-3"},
	"libexpat.so.1":       {"libexpat1"},
	"libgbm.so.1":         {"libgbm1"},
	"libgio-2.0.so.0":     {"libglib2.0-0t64", "libglib2.0-0"},
	"libglib-2.0.so.0":    {"libglib2.0-0t64", "libglib2.0-0"},
	"libgobject-2.0.so.0": {"libglib2.0-0t64", "libglib2.0-0"},
	"libnspr4.so":         {"libnspr4"},
	"libplc4.so":          {"libnspr4"},
	"libplds4.so":         {"libnspr4"},
	"libnss3.so":          {"libnss3"},
	"libnssutil3.so":      {"libnss3"},
	"libsmime3.so":        {"libnss3"},
	"libudev.so.1":        {"libudev1"},
	"libxcb.so.1":         {"libxcb1"},
	"libxkbcommon.so.0":   {"libxkbcommon0"},
}

// installCommand returns the command that installs the missing libraries, or
// "" when the distribution or a library is unknown. On Debian and Ubuntu,
// installable reports which of the named packages apt can install. On Fedora
// and RHEL dnf installs the libraries by the names the browser's own rpm.deps
// lists.
func installCommand(osRelease, rpmDeps string, missing []string, installable func([]string) map[string]bool) string {
	families := osFamilies(osRelease)
	var packages []string
	switch {
	case slices.Contains(families, "debian") || slices.Contains(families, "ubuntu"):
		var candidates []string
		for _, library := range missing {
			candidates = append(candidates, debianPackages[library]...)
		}
		available := installable(candidates)
		for _, library := range missing {
			index := slices.IndexFunc(debianPackages[library], func(name string) bool { return available[name] })
			if index < 0 {
				return ""
			}
			if name := debianPackages[library][index]; !slices.Contains(packages, name) {
				packages = append(packages, name)
			}
		}
		return "sudo apt-get install " + strings.Join(packages, " ")
	case slices.Contains(families, "fedora") || slices.Contains(families, "rhel"):
		capabilities := strings.Fields(rpmDeps)
		for _, library := range missing {
			capability := library + "()(64bit)"
			if !slices.Contains(capabilities, capability) {
				return ""
			}
			packages = append(packages, "'"+capability+"'")
		}
		return "sudo dnf install " + strings.Join(packages, " ")
	}
	return ""
}

// aptInstallable reads `apt-cache policy` output: a package is installable
// when apt has a candidate version for it.
func aptInstallable(policy string) map[string]bool {
	installable := map[string]bool{}
	name := ""
	for line := range strings.Lines(policy) {
		if !strings.HasPrefix(line, " ") {
			name = strings.TrimSuffix(strings.TrimSpace(line), ":")
			continue
		}
		if candidate, ok := strings.CutPrefix(strings.TrimSpace(line), "Candidate:"); ok && strings.TrimSpace(candidate) != "(none)" {
			installable[name] = true
		}
	}
	return installable
}

// osFamilies returns os-release's ID and ID_LIKE values.
func osFamilies(osRelease string) []string {
	var families []string
	for line := range strings.Lines(osRelease) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && (key == "ID" || key == "ID_LIKE") {
			families = append(families, strings.Fields(strings.Trim(value, `"'`))...)
		}
	}
	return families
}

func readOptional(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}
