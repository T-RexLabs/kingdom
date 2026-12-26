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
	"unsafe"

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

func TestWindowsSandboxCommandEnvironment(t *testing.T) {
	proxy := "http://kingdom:secret@127.0.0.1:49222"
	env := windowsSandboxEnvironment([]string{"Path=C:\\malicious", "lang=en_US", "term=xterm", "language=en", "OpenAI_API_KEY=secret", "HTTP_PROXY=unsafe"},
		[]string{`C:\toolchain\bin`}, proxy, `C:\Windows`, `C:\Windows\System32`, `D:\scratch`, `E:\home`)
	for _, entry := range []string{`PATH=C:\Windows\System32;C:\toolchain\bin\bin;C:\toolchain\bin`, `USERPROFILE=E:\home`, `LOCALAPPDATA=E:\home\AppData\Local`, `TEMP=D:\scratch`, "LANG=en_US", "TERM=xterm", "LANGUAGE=en", "HTTPS_PROXY=" + proxy} {
		if !slices.Contains(env, entry) {
			t.Errorf("sandbox environment missing %q", entry)
		}
	}
	if strings.Contains(strings.Join(env, " "), "malicious") || slices.Contains(env, "OpenAI_API_KEY=secret") || slices.Contains(env, "HTTP_PROXY=unsafe") {
		t.Fatal("shell inherited host credentials, tool selection, or proxy")
	}
}

func TestWindowsSandboxPinsProtectedAncestor(t *testing.T) {
	workspace := t.TempDir()
	parent := filepath.Join(workspace, "parent")
	nested := filepath.Join(parent, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(nested, "protected")
	if err := os.WriteFile(protected, []byte("protected"), 0o600); err != nil {
		t.Fatal(err)
	}
	handles, err := pinWindowsSandboxProtectedAncestors(&SandboxSpec{Workspace: workspace, ProtectedPaths: []string{protected}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { closeWindowsSandboxProtectedAncestors(handles) }()
	if len(handles) != 2 {
		t.Fatalf("pinned %d ancestors, want two", len(handles))
	}
	getHandleInformation := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation")
	for _, handle := range handles {
		var flags uint32
		result, _, err := getHandleInformation.Call(uintptr(handle), uintptr(unsafe.Pointer(&flags)))
		if result == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 {
			t.Fatalf("protected ancestor handle must be non-inheritable: flags %#x, error %v", flags, err)
		}
	}
	if err := os.Rename(parent, filepath.Join(workspace, "moved")); err == nil {
		t.Fatal("a pinned ancestor could be renamed")
	}
	if err := os.WriteFile(filepath.Join(nested, "writable"), []byte("allowed"), 0o600); err != nil {
		t.Fatalf("ordinary writes below a pinned ancestor must remain available: %v", err)
	}
	closeWindowsSandboxProtectedAncestors(handles)
	handles = nil
	if err := os.Rename(parent, filepath.Join(workspace, "moved")); err != nil {
		t.Fatalf("the guardian did not release its path pins: %v", err)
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
		Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(),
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
