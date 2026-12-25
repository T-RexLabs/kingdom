package browserinstall

import (
	"errors"
	"strings"
	"testing"
)

const lddOutput = `	linux-vdso.so.1 (0x0000ffff9a5e0000)
	libdl.so.2 => /lib/aarch64-linux-gnu/libdl.so.2 (0x0000ffff9a590000)
	libnss3.so => not found
	libnssutil3.so => not found
	libasound.so.2 => not found
	libc.so.6 => /lib/aarch64-linux-gnu/libc.so.6 (0x0000ffff92000000)
	libnss3.so => not found
`

const rpmDeps = `(libcurl.so()(64bit) or libcurl-gnutls.so.4()(64bit))
ca-certificates
libasound.so.2()(64bit)
libasound.so.2(ALSA_0.9)(64bit)
libnss3.so()(64bit)
libnss3.so(NSS_3.11)(64bit)
libnssutil3.so()(64bit)
`

// aptPolicy is apt-cache policy output from Ubuntu 24.04.
const aptPolicy = `libasound2t64:
  Installed: (none)
  Candidate: 1.2.11-1ubuntu0.5
  Version table:
     1.2.11-1ubuntu0.5 500
        500 http://ports.ubuntu.com/ubuntu-ports noble-updates/main arm64 Packages
libasound2:
  Installed: (none)
  Candidate: (none)
  Version table:
libnss3:
  Installed: 2:3.98-1ubuntu0.2
  Candidate: 2:3.98-1ubuntu0.3
  Version table:
`

func TestAptInstallableReadsCandidates(t *testing.T) {
	got := aptInstallable(aptPolicy)
	if !got["libasound2t64"] || got["libasound2"] || !got["libnss3"] || len(got) != 2 {
		t.Fatalf("installable = %v", got)
	}
}

func TestMissingLibrariesFromLdd(t *testing.T) {
	got := missingLibraries(lddOutput)
	want := []string{"libasound.so.2", "libnss3.so", "libnssutil3.so"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("missing = %q, want %q", got, want)
	}
	if missing := missingLibraries("\tlibc.so.6 => /lib/libc.so.6 (0x1)\n"); len(missing) != 0 {
		t.Fatalf("missing = %q, want none", missing)
	}
}

func TestInstallCommandFollowsTheDistribution(t *testing.T) {
	missing := []string{"libasound.so.2", "libnss3.so", "libnssutil3.so"}
	renamed := func([]string) map[string]bool {
		return map[string]bool{"libasound2t64": true, "libasound2": true, "libnss3": true}
	}
	original := func([]string) map[string]bool { return map[string]bool{"libasound2": true, "libnss3": true} }
	for name, test := range map[string]struct {
		osRelease   string
		installable func([]string) map[string]bool
		want        string
	}{
		"debian 12":            {"ID=debian\nVERSION_ID=\"12\"\n", original, "sudo apt-get install libasound2 libnss3"},
		"ubuntu 24.04":         {"ID=ubuntu\nID_LIKE=debian\n", renamed, "sudo apt-get install libasound2t64 libnss3"},
		"apt has neither name": {"ID=debian\n", func([]string) map[string]bool { return map[string]bool{"libnss3": true} }, ""},
		"fedora":               {"ID=fedora\n", nil, "sudo dnf install 'libasound.so.2()(64bit)' 'libnss3.so()(64bit)' 'libnssutil3.so()(64bit)'"},
		"rocky":                {"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", nil, "sudo dnf install 'libasound.so.2()(64bit)' 'libnss3.so()(64bit)' 'libnssutil3.so()(64bit)'"},
		"arch":                 {"ID=arch\n", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := installCommand(test.osRelease, rpmDeps, missing, test.installable); got != test.want {
				t.Fatalf("command = %q, want %q", got, test.want)
			}
		})
	}
	unknown := []string{"libunknown.so.1"}
	if got := installCommand("ID=debian\n", rpmDeps, unknown, renamed); got != "" {
		t.Fatalf("command for an unknown library = %q, want none", got)
	}
	if got := installCommand("ID=fedora\n", rpmDeps, unknown, nil); got != "" {
		t.Fatalf("dnf command for an unknown library = %q, want none", got)
	}
}

func TestMissingLibrariesErrorNamesLibrariesAndTheFix(t *testing.T) {
	err := error(&MissingLibrariesError{Libraries: []string{"libnss3.so", "libasound.so.2"}, Command: "sudo apt-get install libnss3"})
	want := "the browser needs system libraries that are missing: libnss3.so, libasound.so.2. Install them with: sudo apt-get install libnss3"
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
	err = &MissingLibrariesError{Libraries: []string{"libnss3.so"}}
	if !strings.HasSuffix(err.Error(), "missing: libnss3.so. Install them with the system's package manager.") {
		t.Fatalf("error without a command = %q", err)
	}
	var missing *MissingLibrariesError
	if !errors.As(err, &missing) {
		t.Fatal("the error is not a MissingLibrariesError")
	}
}
