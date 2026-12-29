package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// sseKeepAlive keeps an idle event stream open through proxies.
const sseKeepAlive = 15 * time.Second

// eventStream writes one server-sent event stream: named events with JSON
// data, each flushed at once, and a keepalive comment while it is quiet.
type eventStream struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

// startEventStream starts an event stream on w.
func startEventStream(w http.ResponseWriter) eventStream {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	return eventStream{w: w, rc: http.NewResponseController(w)}
}

// send writes one event and reports whether the client still reads.
func (s eventStream) send(event string, payload any) bool {
	data, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return false
	}
	return s.rc.Flush() == nil
}

// keepAlive writes the keepalive comment.
func (s eventStream) keepAlive() bool {
	if _, err := fmt.Fprint(s.w, ": keepalive\n\n"); err != nil {
		return false
	}
	return s.rc.Flush() == nil
}
