package preview

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"time"

	"kingdom/internal/loopback"
)

// front is a preview's one public address: a Kingdom listener on localhost
// that forwards to the dev server, adds the bridge to its pages, and wakes
// a paused server when someone opens it. It lives as long as the preview
// keeps its port, so its address survives restarts, reinstalls and an
// active run's pauses.
type front struct {
	origin    string
	listeners []net.Listener
	server    *http.Server
	transport *http.Transport
}

// openFront starts p's front on a free port of both loopback addresses.
func (m *Manager) openFront(p *preview) (*front, error) {
	listeners, port, err := loopback.Listen()
	if err != nil {
		return nil, fmt.Errorf("listen for the preview: %w", err)
	}
	host := "localhost:" + strconv.Itoa(port)
	f := &front{origin: "http://" + host}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	f.transport = &http.Transport{
		Proxy: nil,
		// The server's address is the one its readiness check reached: a
		// connection to the other loopback address may never be answered.
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			p.mu.Lock()
			address := ""
			if p.server != nil {
				address = p.server.address
			}
			p.mu.Unlock()
			if address == "" {
				return nil, errNotServing
			}
			return dialer.DialContext(ctx, network, address)
		},
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     90 * time.Second,
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", host
			// The app sees the address the browser uses, so its links,
			// redirects and HMR socket come back through the front.
			r.Out.Host = r.In.Host
			r.SetXForwarded()
			// Pages arrive uncompressed so the bridge can be added; nothing
			// leaves this computer.
			r.Out.Header.Del("Accept-Encoding")
		},
		Transport:      f.transport,
		FlushInterval:  -1,
		ErrorLog:       slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
		ModifyResponse: addBridge,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				slog.Debug("preview request failed", "run_id", p.runID, "error", err)
			}
			writeNotServing(w, m.Status(p.runID))
		},
	}
	f.server = &http.Server{Handler: m.frontHandler(p, host, proxy), ReadHeaderTimeout: 10 * time.Second}
	for _, listener := range listeners {
		go func() {
			if err := f.server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("preview front stopped", "run_id", p.runID, "address", listener.Addr().String(), "error", err)
			}
		}()
	}
	f.listeners = listeners
	return f, nil
}

// close stops the front at once; the server behind it is already gone.
func (f *front) close() {
	_ = f.server.Close()
	_ = loopback.Close(f.listeners...)
	f.transport.CloseIdleConnections()
}

// frontHandler serves the preview to its own host only, so a page that
// rebinds another name to this computer can neither read the app nor wake
// it.
func (m *Manager) frontHandler(p *preview, host string, proxy http.Handler) http.Handler {
	uiOrigin := m.cfg.UIOrigin
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, host) {
			http.Error(w, "This preview is served only at "+host+".", http.StatusMisdirectedRequest)
			return
		}
		if r.URL.Path == bridgePath {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, bridgeScript(uiOrigin))
			return
		}
		if err := m.awaitServing(r.Context(), p, opensThePage(r)); err != nil {
			writeNotServing(w, m.Status(p.runID))
			return
		}
		p.touch(m)
		proxy.ServeHTTP(w, r)
	})
}

var errNotServing = errors.New("the preview is not serving")

// opensThePage reports whether a request is someone opening the app, which
// wakes a paused server: a browser loading a document in a tab or the pane,
// or a client that is no browser. A paused app's own scripts reconnecting,
// an HMR socket or event stream, are no one viewing; nor is another site
// loading the address as an image or script.
func opensThePage(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	if mode == "" {
		return r.Header.Get("Upgrade") == ""
	}
	if mode != "navigate" {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "same-site", "none":
		return true
	}
	// A page elsewhere, Kingdom's own included, opens it only when the
	// person clicked.
	return r.Header.Get("Sec-Fetch-User") == "?1"
}

// awaitServing returns once p's server answers. A paused preview is started
// again if wake is set; one that is starting or installing is waited for. A
// stopped or crashed preview stays as it is: only Kingdom starts those.
func (m *Manager) awaitServing(ctx context.Context, p *preview, wake bool) error {
	woken := false
	for {
		p.mu.Lock()
		state, changed := p.state, p.changed
		serving := state == StateReady && p.server != nil && p.server.address != ""
		p.mu.Unlock()
		switch {
		case serving:
			return nil
		case state == StateStarting || state == StateInstalling:
			select {
			case <-changed:
			case <-ctx.Done():
				return ctx.Err()
			}
		case state == StatePaused && wake && !woken:
			woken = true
			if _, err := m.Start(ctx, p.runID); err != nil {
				return err
			}
		default:
			return errNotServing
		}
	}
}

// addBridge adds the bridge to the app's HTML pages.
func addBridge(response *http.Response) error {
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "text/html") || response.Header.Get("Content-Encoding") != "" ||
		response.Request.Method == http.MethodHead || response.StatusCode == http.StatusNoContent || response.StatusCode == http.StatusPartialContent ||
		response.StatusCode == http.StatusNotModified {
		return nil
	}
	response.Body = withBridge(response.Body)
	response.Header.Del("Content-Length")
	response.ContentLength = -1
	return nil
}

// writeNotServing answers for a preview that does not serve: a short page
// for someone who opened it in a tab of its own.
func writeNotServing(w http.ResponseWriter, status Status) {
	title, text := "Preview Unavailable", "The preview is not running."
	switch status.State {
	case StateStopped:
		title, text = "Preview Stopped", "The preview is stopped. Start it from the run's Preview in Kingdom."
	case StateCrashed:
		title, text = "Preview Crashed", "The preview crashed. Restart it from the run's Preview in Kingdom."
	case StatePaused:
		title, text = "Preview Paused", "The preview paused because no one viewed it. Reload this page to start it again."
	}
	if status.Reason != "" {
		text += " Reason: " + status.Reason + "."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = fmt.Fprintf(w, notServingPage, html.EscapeString(title), html.EscapeString(title), html.EscapeString(text))
}

const notServingPage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;font:15px/1.5 system-ui,sans-serif;color:#1f2328;background:#f6f8fa}
main{max-width:28rem;padding:2rem}h1{font-size:1.125rem;margin:0 0 .5rem}p{margin:0;color:#59636e}
@media (prefers-color-scheme:dark){body{color:#e6edf3;background:#0d1117}p{color:#9198a1}}</style></head>
<body><main><h1>%s</h1><p>%s</p></main></body></html>`
