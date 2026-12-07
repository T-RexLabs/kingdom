package commandsandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/workflow"
)

func TestLiveBrokerColdGoModuleDownload(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_LIVE_GO_DOWNLOAD") != "1" {
		t.Skip("set KINGDOM_TEST_LIVE_GO_DOWNLOAD=1 to download the project modules through the HTTPS broker")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("the shipped Go registry grants apply on Linux and Windows")
	}
	repository := filepath.Join("..", "..")
	policies := filepath.Join(repository, "policies")
	guard, err := policyguard.LoadFromFiles(filepath.Join(policies, "role_policy.yaml"), filepath.Join(policies, "network_policy.yaml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := guard.NetworkScope("builder", workflow.NodeClassDelegatedExecution)
	options := Options{AllowedHosts: scope.AllowedDomains, DeniedCIDRs: scope.DeniedCIDRs}
	t.Run("shipped policy blocks the shared storage redirect", func(t *testing.T) {
		sqlite, err := liveGoModuleDownload(t, repository, "https://proxy.golang.org", options)
		// Go may include signed redirect URLs in its errors. Inspect the error
		// for evidence without writing the raw URL or proxy credentials to logs.
		if err == nil || !strings.Contains(sqlite.Error, "storage.googleapis.com") || !strings.Contains(sqlite.Error, "Forbidden") {
			t.Fatalf("expected the shipped policy to block the SQLite archive redirect to Google Cloud Storage; download failed = %t", err != nil)
		}
	})
	t.Run("operator-approved mirror serves the archives", func(t *testing.T) {
		mirror := os.Getenv("KINGDOM_TEST_GO_MODULE_MIRROR")
		if mirror == "" {
			t.Skip("set KINGDOM_TEST_GO_MODULE_MIRROR to a trusted HTTPS Go module mirror that serves archives without redirects")
		}
		endpoint, err := url.Parse(mirror)
		if err != nil || endpoint.Scheme != "https" || endpoint.User != nil || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Port() != "" && endpoint.Port() != "443") {
			t.Fatal("the module mirror must be a credential-free HTTPS URL on port 443")
		}
		hostname, ok := canonicalHostname(endpoint.Hostname())
		if !ok {
			t.Fatal("the module mirror must use a DNS hostname")
		}
		options.AllowedHosts = append(options.AllowedHosts, hostname)
		sqlite, err := liveGoModuleDownload(t, repository, mirror, options)
		if err != nil || sqlite.Zip == "" {
			t.Fatalf("the approved mirror did not complete the project module download; download failed = %t", err != nil)
		}
		if info, err := os.Stat(sqlite.Zip); err != nil || info.Size() == 0 {
			t.Fatalf("the local cache is missing the SQLite archive: %v", err)
		}
	})
}

type goModuleDownload struct {
	Path  string
	Zip   string
	Error string
}

func liveGoModuleDownload(t *testing.T, repository, moduleProxy string, options Options) (goModuleDownload, error) {
	t.Helper()
	proxy, err := url.Parse(moduleProxy)
	if err != nil || proxy.Hostname() == "" {
		t.Fatal("invalid live module proxy URL")
	}
	probe, finishProbe := context.WithTimeout(t.Context(), 5*time.Second)
	addresses, lookupErr := net.DefaultResolver.LookupNetIP(probe, "ip", proxy.Hostname()+".")
	finishProbe()
	if lookupErr != nil || len(addresses) == 0 {
		t.Skipf("the live HTTPS broker needs direct host DNS for %s", proxy.Hostname())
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
		"GOPROXY=" + moduleProxy, "GOPATH=" + filepath.Join(root, "gopath"), "GOMODCACHE=" + filepath.Join(root, "modules"),
		"GOCACHE=" + filepath.Join(root, "gocache"), "HTTPS_PROXY=" + broker.ProxyURL,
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
