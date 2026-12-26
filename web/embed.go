// Package webui embeds the built web frontend and provides an HTTP handler
// that serves it with SPA (single-page application) fallback routing.
package webui

import (
	"embed"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// contentSecurityPolicy allows the app only its own scripts, styles, fonts
// and API. Images may also be data and blob URLs the app builds (theme assets,
// generated artwork), and fonts blob URLs (a theme draft's uploaded fonts). Forms go only to Kingdom and GitHub's App setup. Nothing
// is inline and nothing is evaluated. The UI frames only showcases, from the
// content listener's origin, and can't be framed itself.
func contentSecurityPolicy(frameOrigin string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self' blob:; connect-src 'self'; " +
		"form-action 'self' https://github.com; frame-src " + frameOrigin + "; frame-ancestors 'none'; object-src 'none'; base-uri 'none'"
}

// isOrigin reports whether value is exactly one http origin, such as
// http://localhost:49231, so it can stand alone as a content policy source.
func isOrigin(value string) bool {
	origin, err := url.Parse(value)
	return err == nil && origin.Scheme == "http" && origin.Host != "" && origin.String() == "http://"+origin.Host &&
		!strings.ContainsAny(origin.Host, "* ")
}

// Handler returns an http.Handler that serves the embedded web UI.
// For any path that does not match a static file, it falls back to
// index.html so that client-side routing works correctly. frameOrigin is the
// showcase content listener's origin, the only one the UI may frame.
func Handler(basePath, frameOrigin string) http.Handler {
	if !isOrigin(frameOrigin) {
		panic("webui: the frame origin must be one http origin, not " + strconv.Quote(frameOrigin))
	}
	policy := contentSecurityPolicy(frameOrigin)
	// Strip the "dist" prefix so files are served from root.
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("webui: failed to sub dist FS: " + err.Error())
	}

	fileServer := http.FileServer(http.FS(sub))
	indexHTML, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic("webui: failed to read index.html: " + err.Error())
	}
	const defaultAPIMetadata = `<meta name="kingdom-api-base" content="/api/v1" />`
	if !strings.Contains(string(indexHTML), defaultAPIMetadata) {
		panic("webui: index.html is missing API base metadata")
	}
	configuredAPIMetadata := `<meta name="kingdom-api-base" content="` + html.EscapeString(strings.TrimSpace(basePath)) + `" />`
	configuredIndexHTML := []byte(strings.Replace(string(indexHTML), defaultAPIMetadata, configuredAPIMetadata, 1))
	serveIndex := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(configuredIndexHTML)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		// The browser's default, so the GitHub App setup form POST still sends
		// an Origin. Kingdom's other responses send no referrer at all.
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// Try to serve the file directly first.
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			serveIndex(w)
			return
		}
		if path == "index.html" {
			serveIndex(w)
			return
		}

		// Check if the file exists in the embedded FS.
		if f, err := sub.Open(path); err == nil {
			f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}

		// SPA fallback: serve index.html for any unmatched path
		// so client-side router handles the route.
		serveIndex(w)
	})
}
