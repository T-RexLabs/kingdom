//go:build windows

package processguardian

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	flatbuffers "github.com/google/flatbuffers/go"
	"golang.org/x/sys/windows"
)

func TestWindowsSandboxProxyEndpoint(t *testing.T) {
	endpoint, err := windowsSandboxProxyEndpoint("http://kingdom:credential@127.0.0.1:49222")
	if err != nil || endpoint != "http://127.0.0.1:49222" {
		t.Fatalf("Windows policy must carry the endpoint without credentials, got %q (%v)", endpoint, err)
	}
	for _, value := range []string{
		"http://127.0.0.1:8080", "http://localhost:49222", "http://[::1]:49222",
		"http://10.0.0.1:49222", "https://127.0.0.1:49222", "http://127.0.0.1:49222/path",
	} {
		if _, err := windowsSandboxProxyEndpoint(value); err == nil {
			t.Errorf("Windows sandbox accepted unsupported proxy endpoint %q", value)
		}
	}
}

func TestWindowsSandboxLoopbackCanary(t *testing.T) {
	_, finish, err := startWindowsSandboxLoopbackCanary()
	if err != nil {
		t.Fatal(err)
	}
	if finish() {
		t.Fatal("an untouched listener reported an incoming connection")
	}

	address, finish, err := startWindowsSandboxLoopbackCanary()
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	connection, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var byteRead [1]byte
	_, _ = connection.Read(byteRead[:]) // Wait for the canary to accept and close.
	if !finish() {
		t.Fatal("listener did not report an incoming connection")
	}
}

func TestWindowsSandboxPolicyEncoding(t *testing.T) {
	filesystem := windowsSandboxPolicy{
		readOnly: []string{`C:\Windows\System32`},
		writable: []string{`C:\workspace`, `C:\scratch`},
		denied:   []string{`C:\`, `C:\workspace\.git`},
	}
	for _, proxy := range []bool{false, true} {
		policy := filesystem
		if proxy {
			policy.proxy = "http://127.0.0.1:49222"
			policy.peer = "Kingdom.CLI_test"
		}
		buffer := encodeWindowsSandboxPolicy(policy)
		if !flatbuffers.BufferHasIdentifier(buffer, "PSEC") {
			t.Fatal("ProcessContainer policy lacks PSEC identifier")
		}
		root := flatbuffers.Table{Bytes: buffer, Pos: flatbuffers.GetUOffsetT(buffer)}
		version := root.Pos + flatbuffers.UOffsetT(root.Offset(4))
		if root.GetUint16(version) != 1 || root.GetUint16(version+2) != 1 {
			t.Fatal("PSEC must require the version that carries the ingress table")
		}
		for _, test := range []struct {
			slot   flatbuffers.VOffsetT
			values []string
		}{{12, policy.writable}, {14, policy.readOnly}, {16, policy.denied}} {
			offset := flatbuffers.UOffsetT(root.Offset(test.slot))
			if offset == 0 || root.VectorLen(offset) != len(test.values) {
				t.Fatal("PSEC omitted a filesystem policy vector")
			}
			for index, expected := range test.values {
				if value := string(root.ByteVector(root.Vector(offset) + flatbuffers.UOffsetT(index*4))); value != expected {
					t.Errorf("PSEC filesystem entry = %q, want %q", value, expected)
				}
			}
		}
		network := flatbuffers.Table{Bytes: buffer, Pos: root.Indirect(root.Pos + flatbuffers.UOffsetT(root.Offset(18)))}
		if network.Offset(10) == 0 {
			t.Fatal("PSEC must explicitly include its deny-default ingress table")
		}
		if (network.Offset(4) != 0) != proxy || (network.Offset(6) != 0) == proxy || (network.Offset(8) != 0) != proxy {
			t.Fatal("PSEC must select either an identity-scoped proxy or direct deny-default egress")
		}
	}
}

func TestWindowsSandboxCommandEnvironment(t *testing.T) {
	proxy := "http://kingdom:secret@127.0.0.1:49222"
	env := windowsSandboxEnvironment([]string{"Path=C:\\malicious", "lang=en_US", "OpenAI_API_KEY=secret", "HTTP_PROXY=unsafe"},
		[]string{`C:\toolchain\bin`}, proxy, `C:\Windows`, `C:\Windows\System32`, `D:\scratch`)
	for _, entry := range []string{`PATH=C:\Windows\System32;C:\toolchain\bin\bin;C:\toolchain\bin`, `USERPROFILE=D:\scratch`, `TEMP=D:\scratch`, "lang=en_US", "HTTPS_PROXY=" + proxy} {
		if !slices.Contains(env, entry) {
			t.Errorf("sandbox environment missing %q", entry)
		}
	}
	if strings.Contains(strings.Join(env, " "), "malicious") || slices.Contains(env, "OpenAI_API_KEY=secret") || slices.Contains(env, "HTTP_PROXY=unsafe") {
		t.Fatal("shell inherited host credentials, tool selection, or proxy")
	}
}

func TestWindowsSandboxNativeProcessContainerProbe(t *testing.T) {
	if os.Getenv("KINGDOM_TEST_WINDOWS_SANDBOX") != "1" {
		t.Skip("requires a serviced Windows 11 host with native ProcessContainer support")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := probeSandbox(ctx, executable); err != nil {
		t.Fatal(err)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	workspace, scratch := t.TempDir(), t.TempDir()
	runner, err := NewRunner(Config{Executable: executable, RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(workspace, "descendant")
	command := Command{Path: filepath.Join(system, "cmd.exe"), Dir: workspace, Args: []string{"/D", "/C", `"%COMSPEC%" /D /C echo success>descendant`}, Sandbox: &SandboxSpec{
		Workspace: workspace, ScratchDir: scratch,
	}}
	handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Error("payload ran before Kingdom acknowledged guardian ownership")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Stdin().Close()
	defer handle.Stdout().Close()
	defer handle.Stderr().Close()
	result, err := handle.Wait(ctx)
	if err != nil || !result.Quiescent || result.Forced || result.ExitCode != 0 || result.EvidenceSHA256 == "" {
		t.Fatalf("guarded native descendant did not settle with durable quiescence: %+v (%v)", result, err)
	}
	contents, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(contents)) != "success" {
		t.Fatalf("native descendant did not write permitted workspace file: %q (%v)", contents, err)
	}
}
