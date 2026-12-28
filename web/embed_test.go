package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerInjectsConfiguredAPIBaseIntoIndexAndFallback(t *testing.T) {
	t.Parallel()

	handler := Handler("/internal/api")
	for _, path := range []string{"/", "/runs/run-1"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		if response.Code != http.StatusOK {
			t.Fatalf("%s status=%d", path, response.Code)
		}
		if !strings.Contains(response.Body.String(), `<meta name="kingdom-api-base" content="/internal/api" />`) {
			t.Fatalf("%s did not receive configured API base metadata", path)
		}
	}
}

// TestHandlerSendsTheUIContentSecurityPolicy pins the page's content policy:
// only Kingdom's own scripts, styles, fonts and API; images also from data and
// blob URLs the app builds, fonts also from blob URLs (theme draft previews); forms only to Kingdom and GitHub's App setup; frames
// only from the localhost host, where showcases and run previews are served; and no framing of the UI. Nothing is inline and nothing is evaluated.
func TestHandlerSendsTheUIContentSecurityPolicy(t *testing.T) {
	t.Parallel()

	const want = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self' blob:; connect-src 'self'; " +
		"form-action 'self' https://github.com; frame-src http://localhost:*; frame-ancestors 'none'; object-src 'none'; base-uri 'none'"
	handler := Handler("/api/v1")
	for _, path := range []string{"/", "/index.html", "/runs/run-1", "/favicon.svg"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s status=%d", path, response.Code)
		}
		if got := response.Header().Values("Content-Security-Policy"); len(got) != 1 || got[0] != want {
			t.Fatalf("%s Content-Security-Policy = %q, want %q", path, got, want)
		}
		// The page keeps the browser's default so its cross-origin form POST to
		// GitHub's App setup still carries an Origin; the API sends none.
		if got := response.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Fatalf("%s Referrer-Policy = %q", path, got)
		}
	}
}
