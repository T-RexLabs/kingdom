// Package browserinstall installs the headless browser that Kingdom drives:
// Chrome for Testing's chrome-headless-shell, at the version pinned in pin.go,
// verified against the size and SHA-256 recorded there.
package browserinstall

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

var (
	// ErrUnsupported reports a platform with no pinned browser.
	ErrUnsupported = errors.New("the browser is not supported on this platform yet")
	// ErrOffline reports that the browser could not be downloaded because
	// the network failed. Installing again later may succeed.
	ErrOffline = errors.New("the browser could not be downloaded; check the network connection and try again")
	// ErrIntegrity reports a download that is not the pinned archive.
	ErrIntegrity = errors.New("the downloaded browser does not match its pinned checksum")
)

// pin identifies one platform's archive of the pinned version.
type pin struct {
	// platform is Chrome for Testing's name for the platform.
	platform string
	size     int64
	sha256   string
}

// release is one archive to install.
type release struct {
	version string
	pin     pin
	url     string
}

// DefaultRoot is where Kingdom keeps its browser: one install per user,
// shared by every project.
func DefaultRoot() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "kingdom", "browser"), nil
}

func pinnedRelease(goos, goarch string) (release, error) {
	p, ok := pins[goos+"/"+goarch]
	if !ok {
		return release{}, ErrUnsupported
	}
	return release{version: Version, pin: p, url: archiveURL(Version, p.platform)}, nil
}

func currentRelease() (release, error) { return pinnedRelease(runtime.GOOS, runtime.GOARCH) }

// archiveURL must match the one in pin_gen.go.
func archiveURL(version, platform string) string {
	return "https://storage.googleapis.com/chrome-for-testing-public/" + version + "/" + platform + "/chrome-headless-shell-" + platform + ".zip"
}

// installDir is where a release is unpacked under root.
func (r release) installDir(root string) string {
	return filepath.Join(root, r.version+"-"+r.pin.platform)
}

// executable is the browser inside an unpacked release.
func (r release) executable(dir string) string {
	folder := "chrome-headless-shell-" + r.pin.platform
	return filepath.Join(dir, folder, "chrome-headless-shell")
}
