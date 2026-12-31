package browserinstall

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

type zipEntry struct {
	name string
	mode fs.FileMode
	body string
}

const testPlatform = "test-platform"

func testArchive(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	if entries == nil {
		dir := "chrome-headless-shell-" + testPlatform + "/"
		entries = []zipEntry{
			{name: dir, mode: fs.ModeDir | 0o755},
			{name: dir + "chrome-headless-shell", mode: 0o755, body: "#!/bin/sh\n"},
			{name: dir + "resources/en-US.pak", mode: 0o644, body: "pak"},
		}
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		header.SetMode(entry.mode)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// serve answers every request with body and counts the requests.
func serve(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func releaseFor(server *httptest.Server, version string, archive []byte) release {
	sum := sha256.Sum256(archive)
	return release{
		version: version,
		pin:     pin{platform: testPlatform, size: int64(len(archive)), sha256: hex.EncodeToString(sum[:])},
		url:     server.URL + "/chrome-headless-shell.zip",
	}
}

// installFor installs the release and closes the installation with the test.
func installFor(t *testing.T, root string, rel release, client *http.Client) (string, error) {
	t.Helper()
	installation, err := install(t.Context(), root, rel, client)
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = installation.Close() })
	return installation.Executable, nil
}

func TestInstallUnpacksTheVerifiedArchive(t *testing.T) {
	archive := testArchive(t)
	server, _ := serve(t, archive)
	root := t.TempDir()
	executable, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client())
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "1.0.0-"+testPlatform, "chrome-headless-shell-"+testPlatform, "chrome-headless-shell")
	if executable != want {
		t.Fatalf("executable = %q, want %q", executable, want)
	}
	info, err := os.Stat(executable)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the browser is not an executable file: %v, %v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(executable), "resources", "en-US.pak")); err != nil || string(data) != "pak" {
		t.Fatalf("resource = %q, %v", data, err)
	}
	assertOnlyEntries(t, root, "1.0.0-"+testPlatform)
}

func TestInstallReusesAnExistingInstallWithoutTheNetwork(t *testing.T) {
	archive := testArchive(t)
	server, requests := serve(t, archive)
	root := t.TempDir()
	rel := releaseFor(server, "1.0.0", archive)
	first, err := installFor(t, root, rel, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	second, err := installFor(t, root, rel, server.Client())
	if err != nil || second != first {
		t.Fatalf("second install = %q, %v; want %q", second, err, first)
	}
	if requests.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", requests.Load())
	}
}

func TestInstallRefusesAnArchiveThatIsNotThePinnedOne(t *testing.T) {
	archive := testArchive(t)
	for name, change := range map[string]func(*release){
		"checksum": func(r *release) { r.pin.sha256 = hex.EncodeToString(make([]byte, sha256.Size)) },
		"too long": func(r *release) { r.pin.size-- },
		"short":    func(r *release) { r.pin.size++ },
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := serve(t, archive)
			root := t.TempDir()
			rel := releaseFor(server, "1.0.0", archive)
			change(&rel)
			if _, err := installFor(t, root, rel, server.Client()); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("install error = %v, want ErrIntegrity", err)
			}
			assertOnlyEntries(t, root)
		})
	}
}

func TestInstallRefusesUnsafeArchiveEntries(t *testing.T) {
	dir := "chrome-headless-shell-" + testPlatform + "/"
	executable := zipEntry{name: dir + "chrome-headless-shell", mode: 0o755, body: "#!/bin/sh\n"}
	for name, entry := range map[string]zipEntry{
		"parent":   {name: "../escape", mode: 0o644, body: "x"},
		"nested":   {name: dir + "../../escape", mode: 0o644, body: "x"},
		"absolute": {name: "/escape", mode: 0o644, body: "x"},
		"symlink":  {name: dir + "link", mode: fs.ModeSymlink | 0o777, body: "/etc/passwd"},
		"device":   {name: dir + "device", mode: fs.ModeDevice | 0o644},
	} {
		t.Run(name, func(t *testing.T) {
			archive := testArchive(t, executable, entry)
			server, _ := serve(t, archive)
			parent := t.TempDir()
			root := filepath.Join(parent, "browser")
			if _, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client()); err == nil {
				t.Fatal("an unsafe archive entry was installed")
			}
			assertOnlyEntries(t, root)
			assertOnlyEntries(t, parent, "browser")
		})
	}
}

func TestInstallRefusesAnArchiveWithoutTheBrowser(t *testing.T) {
	archive := testArchive(t, zipEntry{name: "README", mode: 0o644, body: "no browser"})
	server, _ := serve(t, archive)
	root := t.TempDir()
	if _, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client()); err == nil {
		t.Fatal("an archive without the browser was installed")
	}
	assertOnlyEntries(t, root)
}

func TestConcurrentInstallsDownloadOnce(t *testing.T) {
	archive := testArchive(t)
	server, requests := serve(t, archive)
	root := t.TempDir()
	rel := releaseFor(server, "1.0.0", archive)
	var wait sync.WaitGroup
	executables := make([]string, 4)
	errs := make([]error, 4)
	for i := range executables {
		wait.Go(func() { executables[i], errs[i] = installFor(t, root, rel, server.Client()) })
	}
	wait.Wait()
	for i := range executables {
		if errs[i] != nil || executables[i] != executables[0] {
			t.Fatalf("install %d = %q, %v", i, executables[i], errs[i])
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", requests.Load())
	}
}

func TestInstallOfflineReportsErrOffline(t *testing.T) {
	archive := testArchive(t)
	server, _ := serve(t, archive)
	rel := releaseFor(server, "1.0.0", archive)
	server.Close()
	root := t.TempDir()
	if _, err := installFor(t, root, rel, server.Client()); !errors.Is(err, ErrOffline) {
		t.Fatalf("install error = %v, want ErrOffline", err)
	}
	assertOnlyEntries(t, root)
}

func TestInstallReportsAFailedResponse(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	archive := testArchive(t)
	root := t.TempDir()
	_, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client())
	if err == nil || errors.Is(err, ErrOffline) || errors.Is(err, ErrIntegrity) {
		t.Fatalf("install error = %v, want a failed download", err)
	}
	assertOnlyEntries(t, root)
}

func TestInstallRemovesOtherVersionsNothingUses(t *testing.T) {
	archive := testArchive(t)
	server, _ := serve(t, archive)
	root := t.TempDir()
	old, err := install(t.Context(), root, releaseFor(server, "0.9.0", archive), server.Client())
	if err != nil {
		t.Fatal(err)
	}
	// What an interrupted install leaves behind.
	if err := os.Mkdir(filepath.Join(root, ".install-123"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".download-123"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A Kingdom that still runs the old version keeps it.
	if _, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client()); err != nil {
		t.Fatal(err)
	}
	assertOnlyEntries(t, root, "0.9.0-"+testPlatform, "1.0.0-"+testPlatform)
	if !fileExists(old.Executable) {
		t.Fatal("the version in use lost its browser")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := installFor(t, root, releaseFor(server, "1.0.0", archive), server.Client()); err != nil {
		t.Fatal(err)
	}
	assertOnlyEntries(t, root, "1.0.0-"+testPlatform)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestInstallWaitsForTheLockOnlyWhileItsContextLives(t *testing.T) {
	archive := testArchive(t)
	server, requests := serve(t, archive)
	root := t.TempDir()
	unlock, err := lockRoot(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := install(ctx, root, releaseFor(server, "1.0.0", archive), server.Client()); !errors.Is(err, context.Canceled) {
		t.Fatalf("install error = %v, want context.Canceled", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("downloads = %d while another install held the lock", requests.Load())
	}
}

func TestPinnedReleaseCoversSupportedPlatforms(t *testing.T) {
	for _, platform := range []string{"darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64"} {
		p, ok := pins[platform]
		if !ok || p.size <= 0 || len(p.sha256) != 64 {
			t.Fatalf("pin for %s = %+v", platform, p)
		}
	}
	if _, ok := pins["windows/amd64"]; ok {
		t.Fatal("Windows has a pin, but the browser is not supported there")
	}
	rel, err := pinnedRelease("linux", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://storage.googleapis.com/chrome-for-testing-public/" + Version + "/linux-arm64/chrome-headless-shell-linux-arm64.zip"
	if rel.url != want {
		t.Fatalf("url = %q, want %q", rel.url, want)
	}
	if _, err := pinnedRelease("windows", "amd64"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Windows error = %v, want ErrUnsupported", err)
	}
}

// assertOnlyEntries fails unless dir holds exactly the named entries, besides
// the lock file.
func assertOnlyEntries(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) && len(names) == 0 {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		if entry.Name() != lockName {
			got = append(got, entry.Name())
		}
	}
	if len(got) != len(names) {
		t.Fatalf("%s holds %q, want %q", dir, got, names)
	}
	for i := range got {
		if got[i] != names[i] {
			t.Fatalf("%s holds %q, want %q", dir, got, names)
		}
	}
}
