//go:build darwin || linux

package opencode

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"kingdom/internal/netaccess"
	"kingdom/internal/processguardian"
)

// A real sandboxed curl reaches an allowed app on this machine directly, is
// refused another local port and Kingdom's own port even when it's listed,
// and gets Kingdom's reason from the proxy for a host the level refuses.
func TestShellReachesWhatItsInternetAccessAllows(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl is not installed")
	}
	app, other, kingdom := localServer(t, "app"), localServer(t, "other"), localServer(t, "kingdom")
	policy := netaccess.Policy{
		Level:        netaccess.Limited,
		Allowed:      allowed(t, "localhost:"+app, "localhost:"+kingdom),
		KingdomPorts: []int{mustPort(t, kingdom)},
	}
	script := fmt.Sprintf(`set -u
curl -sS --max-time 5 http://localhost:%[1]s/ ; echo " app=$?"
curl -sS --max-time 5 http://localhost:%[2]s/ >/dev/null 2>&1; echo "other=$?"
curl -sS --max-time 5 http://localhost:%[3]s/ >/dev/null 2>&1; echo "kingdom=$?"
curl -s --max-time 5 http://refused.example/ ; echo " plain=$?"
curl -sS --max-time 5 https://refused.example/ 2>&1 | head -1
`, app, other, kingdom)
	output := runSandboxedShell(t, curl, policy, script)
	for _, want := range []string{
		"app app=0", "other=7", "kingdom=7",
		"Kingdom refused refused.example:80: it isn't in Allowed Hosts, and this run's Internet Access is Limited",
		"CONNECT tunnel failed, response 403",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in:\n%s", want, output)
		}
	}
}

// The public web under each level, against the real network:
//
//	KINGDOM_TEST_LIVE_NETWORK=1 go test ./internal/providers/opencode -run LiveShellPublic
func TestLiveShellPublicWebFollowsTheLevel(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_LIVE_NETWORK") != "1" {
		t.Skip("set KINGDOM_TEST_LIVE_NETWORK=1 to reach the public web")
	}
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl is not installed")
	}
	script := `curl -s -o /dev/null -w "%{http_code}" --max-time 20 https://example.com/; echo " https=$?"
curl -s -o /dev/null -w "%{http_code}" --max-time 20 http://example.com/; echo " http=$?"`
	if output := runSandboxedShell(t, curl, netaccess.Policy{Level: netaccess.Full}, script); !strings.Contains(output, "200 https=0") || !strings.Contains(output, "200 http=0") {
		t.Errorf("Full did not reach the public web:\n%s", output)
	}
	if output := runSandboxedShell(t, curl, netaccess.Policy{Level: netaccess.Limited}, script); !strings.Contains(output, "403 http=0") || strings.Contains(output, "200 https=0") {
		t.Errorf("Limited reached a host it doesn't list:\n%s", output)
	}
}

func runSandboxedShell(t *testing.T, curl string, policy netaccess.Policy, script string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, err := newCommandSandboxConfig(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.runtimeRoot = t.TempDir()
	// The sandbox finds curl on the PATH Kingdom started with.
	cfg.tools, cfg.languages, cfg.home = discoverShellTools(append(os.Environ(), "PATH="+filepath.Dir(curl)+":/usr/bin:/bin"), nil)
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: cfg.runtimeRoot, CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandboxMode(ctx, true); err != nil {
		if runtime.GOOS == "darwin" || os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
			t.Fatal(err)
		}
		t.Skipf("native sandbox is unavailable: %v", err)
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := writableTempDir(t)
	if err := processguardian.CreateHomeFolders(home); err != nil {
		t.Fatal(err)
	}
	sandbox, err := cfg.kingdomCommandSandbox(ctx, policy, workspace, workspace, t.TempDir(), home)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runner.Start(ctx, processguardian.Command{Path: "/bin/sh", Args: []string{"-c", script}, Dir: workspace, Sandbox: &sandbox.spec}, func(context.Context, processguardian.Ownership) error { return nil })
	if err != nil {
		sandbox.close(processguardian.Result{Quiescent: true})
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	go func() { _, _ = io.Copy(io.Discard, handle.Stderr()) }()
	output, _ := io.ReadAll(handle.Stdout())
	result, err := handle.Wait(ctx)
	sandbox.close(result)
	if err != nil {
		t.Fatalf("shell: %v\n%s", err, output)
	}
	return string(output)
}

func localServer(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	t.Cleanup(server.Close)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func allowed(t *testing.T, entries ...string) []netaccess.Host {
	t.Helper()
	var hosts []netaccess.Host
	for _, entry := range entries {
		host, err := netaccess.ParseHost(entry)
		if err != nil {
			t.Fatal(err)
		}
		hosts = append(hosts, host)
	}
	return hosts
}

func mustPort(t *testing.T, port string) int {
	t.Helper()
	value, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
