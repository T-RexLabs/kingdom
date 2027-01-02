package browserruntime

import (
	"net"
	"net/url"
	"sync"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// maxRequestedHosts bounds the hosts a tab lists between calls.
const maxRequestedHosts = 200

// RequestedHosts returns the hosts, as host:port, that the tab's pages asked
// for over http or https since the last call, each once.
func (t *Tab) RequestedHosts() []string { return t.requests.take() }

// watchRequests records the host of every request the tab's pages send.
func (t *Tab) watchRequests() {
	requests := chromedp.Events(t.ctx, network.RequestWillBeSent)
	go func() {
		for request, err := range requests {
			if err != nil {
				return
			}
			if host := requestHost(request.Request.URL); host != "" {
				t.requests.add(host)
			}
		}
	}()
}

func requestHost(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	port := parsed.Port()
	switch {
	case port != "":
	case parsed.Scheme == "https":
		port = "443"
	case parsed.Scheme == "http":
		port = "80"
	default:
		return ""
	}
	return net.JoinHostPort(parsed.Hostname(), port)
}

type requestLog struct {
	mu    sync.Mutex
	hosts []string
}

func (r *requestLog) add(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, seen := range r.hosts {
		if seen == host {
			return
		}
	}
	if len(r.hosts) < maxRequestedHosts {
		r.hosts = append(r.hosts, host)
	}
}

func (r *requestLog) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	hosts := r.hosts
	r.hosts = nil
	return hosts
}
