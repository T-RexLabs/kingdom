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

// requestsLocalhost reports whether the request names the localhost host or
// one under it, which Kingdom leaves to agent content (see canonicalOrigin).
func requestsLocalhost(r *http.Request) bool {
	host := r.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// canonicalHost is the address a localhost request should have used: the
// loopback IP the connection reached, with the port the browser asked for (a
// port forward or SSH tunnel can put the two ports apart).
func canonicalHost(r *http.Request) (string, bool) {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return "", false
	}
	ip, _, err := net.SplitHostPort(local.String())
	if err != nil {
		return "", false
	}
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		return net.JoinHostPort(ip, port), true
	}
	if strings.Contains(ip, ":") {
		return "[" + ip + "]", true
	}
	return ip, true
}

// redirectToCanonicalHost sends a browser that asked for localhost to
// Kingdom's loopback address. The redirect is never cached: an agent preview
// may later use the same port on localhost.
func redirectToCanonicalHost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, ok := canonicalHost(r)
	if !ok {
		writeCanonicalError(w, http.StatusMisdirectedRequest, errorcatalog.CodePolicyViolation, "Kingdom does not answer on localhost. Open it at its loopback address.", "api.host", nil)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeCanonicalError(w, http.StatusMisdirectedRequest, errorcatalog.CodePolicyViolation, fmt.Sprintf("Kingdom does not answer on localhost. Use %s://%s.", scheme, host), "api.host", nil)
		return
	}
	target := url.URL{Scheme: scheme, Host: host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
}
