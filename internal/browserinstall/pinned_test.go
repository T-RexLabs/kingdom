package browserinstall

import (
	"errors"
	"os"
	"testing"
	"time"
)

// CacheEnv names a folder that real-browser tests install the pinned browser
// into. make test-sandbox sets it; without it these tests skip, so ordinary
// test runs never download the browser.
const CacheEnv = "KINGDOM_TEST_BROWSER_CACHE"

func TestInstallThePinnedBrowser(t *testing.T) {
	root := os.Getenv(CacheEnv)
	if root == "" {
		t.Skipf("set %s to download and check the pinned browser", CacheEnv)
	}
	started := time.Now()
	installation, err := Install(t.Context(), root)
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer installation.Close()
	t.Logf("installed %s in %v", installation.Executable, time.Since(started).Round(time.Millisecond))
	if err := CheckLibraries(t.Context(), installation.Executable); err != nil {
		t.Fatal(err)
	}
}
