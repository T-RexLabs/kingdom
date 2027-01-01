package loopback

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"kingdom/internal/testutil"
)

// A server that stops before Serve takes up one of its listeners leaves that
// listener open; Close shuts it too, and a listener Serve closed is no error.
func TestCloseShutsListenersTheServerNeverTookUp(t *testing.T) {
	listeners, _, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listeners[0]) }()
	// Serve has taken up the first listener once it answers.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if response, err := http.Get("http://" + listeners[0].Addr().String()); err == nil {
			_ = response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never answered")
		}
	}
	if err := server.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("serve ended with %v", err)
	}
	if err := Close(listeners...); err != nil {
		t.Fatalf("close: %v", err)
	}
	testutil.RequireNotListening(t, listeners...)
}
