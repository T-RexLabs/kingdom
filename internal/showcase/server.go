package showcase

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"kingdom/internal/loopback"
)

// contentPolicy is sent with every response of the content listener. A page
// runs in a sandbox with an opaque origin, so it has no cookies or storage of
// Kingdom's and cannot read what frames it; it loads nothing from the network,
// and only Kingdom's UI host may frame it, whatever port it is reached on. A
// policy cannot name an IPv6 address, so a UI served on [::1] cannot frame it.
const contentPolicy = "sandbox allow-scripts allow-popups; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors http://127.0.0.1:*"

// ContentPath is where the content listener serves a showcase version.
func ContentPath(showcaseID, digest string) string {
	return "/showcases/" + showcaseID + "/" + digest
}

// contentReader finds a version's page.
type contentReader interface {
	Content(ctx context.Context, showcaseID, digest string) (string, bool, error)
}

// contentHandler serves showcase pages to the host it was given, and nothing
// else: no API, no cookies, and no other host, so a page rebound to another
// name, or reached on Kingdom's own UI host, is refused.
func contentHandler(pages contentReader, host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /showcases/{showcase}/{digest}", func(w http.ResponseWriter, r *http.Request) {
		digest := r.PathValue("digest")
		html, found, err := pages.Content(r.Context(), r.PathValue("showcase"), digest)
		if err != nil {
			slog.Warn("serve showcase", "error", err)
			http.Error(w, "The showcase could not be read.", http.StatusInternalServerError)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		header := w.Header()
		header.Set("Content-Type", "text/html; charset=utf-8")
		// The address names the page's digest, so it never changes.
		header.Set("Cache-Control", "private, max-age=31536000, immutable")
		header.Set("ETag", `"`+digest+`"`)
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(html))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		if !strings.EqualFold(r.Host, host) {
			http.Error(w, "Showcases are served only at "+host+".", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Server is the content listener: a loopback server that holds only showcase
// pages, apart from Kingdom's UI and API.
type Server struct {
	origin    string
	listeners []net.Listener
	server    *http.Server
}

// Serve starts the content listener on a free loopback port.
func Serve(pages contentReader) (*Server, error) {
	listeners, port, err := loopback.Listen()
	if err != nil {
		return nil, err
	}
	host := "localhost:" + strconv.Itoa(port)
	s := &Server{
		origin:    "http://" + host,
		listeners: listeners,
		server:    &http.Server{Handler: contentHandler(pages, host), ReadHeaderTimeout: 10 * time.Second},
	}
	for _, listener := range listeners {
		go func() {
			if err := s.server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("showcase content listener stopped", "address", listener.Addr().String(), "error", err)
			}
		}()
	}
	return s, nil
}

// Origin is the content listener's origin, such as http://localhost:51234.
func (s *Server) Origin() string { return s.origin }

// Close stops the listeners, letting requests in flight finish until ctx ends.
func (s *Server) Close(ctx context.Context) error {
	err := s.server.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, s.server.Close())
	}
	return errors.Join(err, loopback.Close(s.listeners...))
}
