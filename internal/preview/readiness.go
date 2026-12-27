package preview

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"time"
)

// waitReady requests url until the server answers the way Playwright's
// webServer counts it up (2xx, 3xx, or 400–403), the context ends, or exited
// closes, and returns the address that answered. Browsers open localhost,
// and a server may listen on either loopback address, so the client dials
// localhost and falls back between the two.
func waitReady(ctx context.Context, url string, exited <-chan struct{}) (string, error) {
	client := &http.Client{
		Timeout:       time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{DisableKeepAlives: true, Proxy: nil},
	}
	defer client.CloseIdleConnections()
	delay := 50 * time.Millisecond
	for {
		var address string
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { address = info.Conn.RemoteAddr().String() }}
		request, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		if response, err := client.Do(request); err == nil {
			_ = response.Body.Close()
			if code := response.StatusCode; code >= 200 && code < 400 || code >= 400 && code <= 403 {
				return address, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-exited:
			return "", errServerExited
		case <-time.After(delay):
		}
		delay = min(delay*2, 250*time.Millisecond)
	}
}

var errServerExited = errors.New("the server exited")
