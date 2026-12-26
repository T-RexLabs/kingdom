package javaagent

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kingdom/internal/testutil"
)

// testJDK is the JDK in JAVA_HOME; JVM tests are skipped without one.
func testJDK(t *testing.T) string {
	t.Helper()
	jdk := os.Getenv("JAVA_HOME")
	if _, err := os.Stat(filepath.Join(jdk, "bin", "javac")); jdk == "" || err != nil {
		t.Skip("set JAVA_HOME to a JDK to build the Java agent")
	}
	return jdk
}

func TestBuildCachesTheJarAndRemovesOlderOnes(t *testing.T) {
	jdk := testJDK(t)
	directory := t.TempDir()
	older := filepath.Join(directory, jarPrefix+"000000000000.jar")
	if err := os.WriteFile(older, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	jar, err := Build(t.Context(), jdk, directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(older); !os.IsNotExist(err) {
		t.Errorf("a jar from another source was kept: %v", err)
	}
	// The cached jar is used without compiling again, even with no JDK.
	again, err := Build(t.Context(), filepath.Join(t.TempDir(), "no-jdk"), directory)
	if err != nil || again != jar {
		t.Fatalf("cached build = %q, %v; want %q", again, err, jar)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("agent folder holds %v (%v), want only the jar", entries, err)
	}
}

func TestBuildNamesTheMissingCompiler(t *testing.T) {
	jre := t.TempDir()
	_, err := Build(t.Context(), jre, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), filepath.Join(jre, "bin", "javac")) {
		t.Fatalf("error = %v, want it to name the missing javac", err)
	}
}

func TestBuildRefusesAFolderWithASpace(t *testing.T) {
	if _, err := Build(t.Context(), t.TempDir(), filepath.Join(t.TempDir(), "java agent")); err == nil || !strings.Contains(err.Error(), "space") {
		t.Fatalf("error = %v, want the space named", err)
	}
}

// The agent answers the proxy's challenge with the credential from
// HTTPS_PROXY, and gives it to no other host.
func TestAgentAnswersTheProxyChallenge(t *testing.T) {
	jdk := testJDK(t)
	jar, err := Build(t.Context(), jdk, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proxy := newChallengingProxy(t, "kingdom", "pa:ss@word")
	probe := filepath.Join(t.TempDir(), "Probe.java")
	if err := os.WriteFile(probe, []byte(`
import java.net.*;
public class Probe { public static void main(String[] a) throws Exception {
  HttpURLConnection c = (HttpURLConnection) new URI("https://repository.example/").toURL().openConnection();
  try { c.getResponseCode(); } catch (java.io.IOException e) { System.out.println(e.getMessage()); }
  System.out.println("other host: " + Authenticator.requestPasswordAuthentication("other.example", null, 443, "https", "", "basic"));
}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), testutil.HangTimeout)
	defer cancel()
	java := exec.CommandContext(ctx, filepath.Join(jdk, "bin", "java"), "-javaagent:"+jar, probe)
	java.Env = []string{"HTTPS_PROXY=http://kingdom:" + strings.NewReplacer(":", "%3A", "@", "%40").Replace("pa:ss@word") + "@" + proxy.address}
	output, err := java.CombinedOutput()
	if err != nil {
		t.Fatalf("probe failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "403") {
		t.Errorf("the tunnel never got past the challenge:\n%s", output)
	}
	if !strings.Contains(string(output), "other host: null") {
		t.Errorf("another host was offered the credential:\n%s", output)
	}
	if !proxy.authenticated() {
		t.Error("the proxy never received the credential")
	}
}

func TestAgentLeavesAJVMWithoutAProxyAlone(t *testing.T) {
	jdk := testJDK(t)
	jar, err := Build(t.Context(), jdk, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), testutil.HangTimeout)
	defer cancel()
	for _, proxy := range []string{"", "http://127.0.0.1:1"} {
		java := exec.CommandContext(ctx, filepath.Join(jdk, "bin", "java"), "-javaagent:"+jar, "-version")
		java.Env = []string{"HTTPS_PROXY=" + proxy}
		if output, err := java.CombinedOutput(); err != nil {
			t.Errorf("HTTPS_PROXY=%q stopped the JVM: %v\n%s", proxy, err, output)
		}
	}
}

// challengingProxy answers CONNECT with 407 until it receives the expected
// Basic credential, then refuses the tunnel with 403.
type challengingProxy struct {
	address string
	mu      sync.Mutex
	passed  bool
}

func newChallengingProxy(t *testing.T, user, password string) *challengingProxy {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	proxy := &challengingProxy{address: listener.Addr().String()}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				reader := bufio.NewReader(connection)
				for {
					request, err := http.ReadRequest(reader)
					if err != nil {
						return
					}
					if request.Method == http.MethodConnect && request.Header.Get("Proxy-Authorization") == want {
						proxy.mu.Lock()
						proxy.passed = true
						proxy.mu.Unlock()
						_, _ = connection.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
						return
					}
					_, _ = connection.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"kingdom\"\r\nContent-Length: 0\r\n\r\n"))
				}
			}()
		}
	}()
	return proxy
}

func (p *challengingProxy) authenticated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.passed
}
