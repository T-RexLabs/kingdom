package commandsandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"kingdom/internal/netaccess"
)

func TestLiveBrokerColdGoModuleDownload(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_LIVE_GO_DOWNLOAD") != "1" {
		t.Skip("set KINGDOM_TEST_LIVE_GO_DOWNLOAD=1 to download the project modules through the command proxy")
	}
	repository := filepath.Join("..", "..")
	// Limited reaches the package registries and nothing else.
	options := Options{Policy: netaccess.Policy{Level: netaccess.Limited}}
	// The proxy redirects large archives, such as SQLite's, to Cloud Storage.
	sqlite, err := liveGoModuleDownload(t, repository, options)
	if err != nil || sqlite.Zip == "" {
		t.Fatalf("Limited access did not complete the project module download; download failed = %t", err != nil)
	}
	if info, err := os.Stat(sqlite.Zip); err != nil || info.Size() == 0 {
		t.Fatalf("the local cache is missing the SQLite archive: %v", err)
	}
}

type goModuleDownload struct {
	Path string
	Zip  string
}

// liveGoModuleDownload downloads the repository's modules with an empty
// cache through the public Go module proxy and the broker.
func liveGoModuleDownload(t *testing.T, repository string, options Options) (goModuleDownload, error) {
	t.Helper()
	const moduleProxy = "proxy.golang.org"
	probe, finishProbe := context.WithTimeout(t.Context(), 5*time.Second)
	addresses, lookupErr := net.DefaultResolver.LookupNetIP(probe, "ip", moduleProxy+".")
	finishProbe()
	if lookupErr != nil || len(addresses) == 0 {
		t.Skipf("the live command proxy needs direct host DNS for %s", moduleProxy)
	}
	root := t.TempDir()
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(repository, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	broker, err := NewBroker(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	goBinary := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBinary += ".exe"
	}
	command := exec.CommandContext(ctx, goBinary, "mod", "download", "-json")
	command.Dir = root
	command.Env = []string{
		"HOME=" + root, "USERPROFILE=" + root, "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local",
		"GOPROXY=https://" + moduleProxy, "GOPATH=" + filepath.Join(root, "gopath"), "GOMODCACHE=" + filepath.Join(root, "modules"),
		"GOCACHE=" + filepath.Join(root, "gocache"), "HTTPS_PROXY=" + broker.ProxyURL,
		// A writable module cache lets the test's temporary folder be removed.
		"GOFLAGS=-modcacherw",
	}
	if runtime.GOOS == "windows" {
		command.Env = append(command.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	stdout, downloadErr := command.Output()
	var sqlite goModuleDownload
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	for {
		var result goModuleDownload
		if err := decoder.Decode(&result); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal("Go did not return valid module download results")
		}
		if result.Path == "modernc.org/sqlite" {
			sqlite = result
		}
	}
	return sqlite, downloadErr
}
