package commandsandbox

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kingdom/internal/processguardian"

	"kingdom/internal/netaccess"
)

func TestMain(m *testing.M) {
	if code, handled := processguardian.DispatchHiddenMode(os.Args); handled {
		os.Exit(code)
	}
	if len(os.Args) == 3 && os.Args[1] == "--native-test-https-client" {
		if err := runNativeTestHTTPSClient(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLinuxNativeHTTPSBroker(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") != "1" {
		t.Skip("set KINGDOM_TEST_LINUX_NATIVE_SANDBOX=1 on a namespace-capable Linux host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeSandbox(ctx); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "approved native response")
	}))
	defer upstream.Close()
	var dials atomic.Int32
	broker, err := NewBroker(ctx, Options{
		Policy: limitedTo(t, approvedHost), SocketDir: "/tmp",
		dialer: netaccess.Dialer{Lookup: func(_ context.Context, name string) ([]netip.Addr, error) {
			if name != approvedHost {
				return nil, fmt.Errorf("unexpected fixture hostname")
			}
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		},
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != "1.1.1.1:443" {
					return nil, fmt.Errorf("unexpected fixture address")
				}
				dials.Add(1)
				var dialer net.Dialer
				return dialer.DialContext(ctx, "tcp", upstream.Listener.Addr().String())
			}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	workspace := t.TempDir()
	fixture, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	client := filepath.Join(workspace, "fixture-client")
	if err := os.WriteFile(client, data, 0o700); err != nil {
		t.Fatal(err)
	}
	handle, err := runner.Start(ctx, processguardian.Command{
		Path: "/bin/sh", Dir: workspace,
		Args: []string{"-c", `exec "$1" --native-test-https-client "$2"`, "native-test", client, upstream.Listener.Addr().String()},
		Sandbox: &processguardian.SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), ProxyURL: broker.ProxyURL, ProxySocket: broker.SocketPath,
		},
	}, func(context.Context, processguardian.Ownership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Stdout().Close()
	defer handle.Stderr().Close()
	_ = handle.Stdin().Close()
	result, err := handle.Wait(ctx)
	if err != nil {
		_ = handle.Cancel(context.Background())
		t.Fatal(err)
	}
	diagnostic, err := io.ReadAll(handle.Stderr())
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || !result.Quiescent || result.Forced || result.EvidenceSHA256 == "" || dials.Load() != 1 {
		t.Fatalf("native HTTPS verification failed, exit=%d quiescent=%t forced=%t dials=%d: %s",
			result.ExitCode, result.Quiescent, result.Forced, dials.Load(), diagnostic)
	}
}

func runNativeTestHTTPSClient(hostListener string) error {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		// The broker still checks the real SNI for this local TLS fixture.
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	response, err := client.Get("https://" + approvedHost)
	if err != nil {
		return fmt.Errorf("approved HTTPS request: %w", err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "approved native response" {
		return fmt.Errorf("unexpected HTTPS fixture response: %q, %v", body, err)
	}
	response, err = client.Get("https://denied.example")
	if err == nil {
		_ = response.Body.Close()
		return fmt.Errorf("unapproved HTTPS request was allowed")
	}
	connection, err := net.DialTimeout("tcp4", hostListener, time.Second)
	if err == nil {
		_ = connection.Close()
		return fmt.Errorf("host loopback listener was directly reachable")
	}
	return nil
}
