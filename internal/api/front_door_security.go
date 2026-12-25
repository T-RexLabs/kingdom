package api

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"kingdom/internal/core/errorcatalog"
)

// apiContentSecurityPolicy is the front door's default: a response renders
// nothing and may not be framed. The web UI handler widens it for its pages.
const apiContentSecurityPolicy = "default-src 'none'; frame-ancestors 'none'"

// setBrowserSecurityHeaders applies the headers every Kingdom response carries.
// Handlers may replace the content policy for the content they serve.
func setBrowserSecurityHeaders(header http.Header) {
	header.Set("Content-Security-Policy", apiContentSecurityPolicy)
	header.Set("X-Frame-Options", "DENY")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
}

// requestsLocalhost reports whether the request names the localhost host,
// which Kingdom leaves to agent content (see canonicalOrigin).
func requestsLocalhost(r *http.Request) bool {
	host := r.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	return strings.EqualFold(host, "localhost")
}

// redirectToCanonicalHost sends a browser that asked for localhost to the
// loopback address the connection reached. The redirect is never cached: an
// agent preview may later use the same port on localhost.
func redirectToCanonicalHost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		writeCanonicalError(w, http.StatusMisdirectedRequest, errorcatalog.CodePolicyViolation, "Kingdom does not answer on localhost. Open it at its loopback address.", "api.host", nil)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeCanonicalError(w, http.StatusMisdirectedRequest, errorcatalog.CodePolicyViolation, fmt.Sprintf("Kingdom does not answer on localhost. Use %s.", local), "api.host", nil)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	target := url.URL{Scheme: scheme, Host: local.String(), Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
}
