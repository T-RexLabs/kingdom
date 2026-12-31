package showcase

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

const pageDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type pages map[string]string

func (p pages) Content(_ context.Context, showcaseID, digest string) (string, bool, error) {
	html, found := p[showcaseID+"/"+digest]
	return html, found, nil
}

func serveTestPages(t *testing.T) *Server {
	t.Helper()
	server, err := Serve(pages{"shc_1/" + pageDigest: "<p>Hello</p>"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	return server
}

// get sends a request to the listener's IPv4 address with the given Host.
func get(t *testing.T, server *Server, method, host, path string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(method, "http://"+server.listeners[0].Addr().String()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

func TestContentListenerServesOnlyShowcasePagesToItsHost(t *testing.T) {
	server := serveTestPages(t)
	host := strings.TrimPrefix(server.Origin(), "http://")
	if !strings.HasPrefix(host, "localhost:") {
		t.Fatalf("origin %q is not on localhost", server.Origin())
	}
	port := strings.TrimPrefix(host, "localhost:")
	page := ContentPath("shc_1", pageDigest)
	for _, tc := range []struct {
		name, method, host, path string
		status                   int
		body                     string
	}{
		{"page", http.MethodGet, host, page, http.StatusOK, "<p>Hello</p>"},
		{"head", http.MethodHead, host, page, http.StatusOK, ""},
		{"host in capitals", http.MethodGet, "LOCALHOST:" + port, page, http.StatusOK, "<p>Hello</p>"},
		{"other digest", http.MethodGet, host, ContentPath("shc_1", strings.Repeat("f", 64)), http.StatusNotFound, ""},
		{"other showcase", http.MethodGet, host, ContentPath("shc_2", pageDigest), http.StatusNotFound, ""},
		{"other path", http.MethodGet, host, "/v1/runs", http.StatusNotFound, ""},
		{"root", http.MethodGet, host, "/", http.StatusNotFound, ""},
		{"post", http.MethodPost, host, page, http.StatusMethodNotAllowed, ""},
		{"UI host", http.MethodGet, "127.0.0.1:" + port, page, http.StatusMisdirectedRequest, ""},
		{"IPv6 host", http.MethodGet, "[::1]:" + port, page, http.StatusMisdirectedRequest, ""},
		{"rebound name", http.MethodGet, "attacker.example:" + port, page, http.StatusMisdirectedRequest, ""},
		{"no port", http.MethodGet, "localhost", page, http.StatusMisdirectedRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, body := get(t, server, tc.method, tc.host, tc.path)
			if response.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", response.StatusCode, tc.status)
			}
			if tc.status == http.StatusOK && body != tc.body {
				t.Fatalf("body %q, want %q", body, tc.body)
			}
			header := response.Header
			for name, want := range map[string]string{
				"Content-Security-Policy": contentPolicy,
				"X-Content-Type-Options":  "nosniff",
				"Referrer-Policy":         "no-referrer",
			} {
				if got := header.Get(name); got != want {
					t.Fatalf("%s = %q, want %q", name, got, want)
				}
			}
			if cookies := header.Values("Set-Cookie"); len(cookies) != 0 {
				t.Fatalf("the content listener set cookies: %v", cookies)
			}
			if tc.status == http.StatusOK {
				for name, want := range map[string]string{
					"Content-Type":   "text/html; charset=utf-8",
					"Cache-Control":  "private, max-age=31536000, immutable",
					"ETag":           `"` + pageDigest + `"`,
					"Content-Length": "12",
				} {
					if got := header.Get(name); got != want {
						t.Fatalf("%s = %q, want %q", name, got, want)
					}
				}
			}
		})
	}
}

// The policy keeps a page sandboxed, offline and framed only by Kingdom's UI.
// A browser that has the page asks whether it changed, and is told it did not.
func TestContentListenerAnswersConditionalRequests(t *testing.T) {
	server := serveTestPages(t)
	request, _ := http.NewRequest(http.MethodGet, "http://"+server.listeners[0].Addr().String()+ContentPath("shc_1", pageDigest), nil)
	request.Host = strings.TrimPrefix(server.Origin(), "http://")
	request.Header.Set("If-None-Match", `"`+pageDigest+`"`)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotModified || response.Header.Get("Content-Security-Policy") != contentPolicy {
		t.Fatalf("status %d, policy %q", response.StatusCode, response.Header.Get("Content-Security-Policy"))
	}
}

func TestContentPolicySandboxesPagesOffline(t *testing.T) {
	for _, directive := range []string{"sandbox allow-scripts allow-popups;", "default-src 'none'", "connect-src 'none'", "form-action 'none'", "frame-ancestors http://127.0.0.1:*"} {
		if !strings.Contains(contentPolicy, directive) {
			t.Fatalf("the content policy lacks %q", directive)
		}
	}
	// Browsers reject an IPv6 literal in a source expression.
	if strings.Contains(contentPolicy, "[") {
		t.Fatal("the content policy names an IPv6 address, which browsers ignore")
	}
	if strings.Contains(contentPolicy, "allow-same-origin") {
		t.Fatal("a page would share an origin")
	}
}

// Browsers try [::1] first for localhost, so the listener holds the port on
// both loopback addresses and no other program can answer there.
func TestContentListenerHoldsItsPortOnBothLoopbackAddresses(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("this host has no IPv6 loopback")
	}
	_ = probe.Close()
	server := serveTestPages(t)
	if len(server.listeners) != 2 {
		t.Fatalf("%d listeners, want IPv4 and IPv6", len(server.listeners))
	}
	port := strings.TrimPrefix(server.Origin(), "http://localhost:")
	for _, address := range []string{"127.0.0.1:" + port, "[::1]:" + port} {
		if other, err := net.Listen("tcp", address); err == nil {
			_ = other.Close()
			t.Fatalf("another program could listen at %s", address)
		}
	}
	request, _ := http.NewRequest(http.MethodGet, "http://[::1]:"+port+ContentPath("shc_1", pageDigest), nil)
	request.Host = "localhost:" + port
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("the IPv6 listener did not serve the page: %v %v", response, err)
	}
	response.Body.Close()
}

func TestContentListenerStopsOnClose(t *testing.T) {
	server, err := Serve(pages{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for _, listener := range server.listeners {
		if conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second); err == nil {
			conn.Close()
			t.Fatalf("%s still accepts connections", listener.Addr())
		}
	}
}
