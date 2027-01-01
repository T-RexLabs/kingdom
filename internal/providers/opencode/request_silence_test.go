package opencode

import (
	"testing"
	"time"

	"kingdom/internal/core/providerexecution"
)

// silenceFixture is a request whose session last spoke an hour ago, with a
// command bridge that may hold its registration.
func silenceFixture(t *testing.T) (*execution, *commandBridge, providerexecution.RequestIdentity) {
	t.Helper()
	identity := providerexecution.RequestIdentity{SessionID: "ses_quiet", RequestID: "msg_quiet", ProfileID: "profile-quiet"}
	quiet := &capture{changed: make(chan struct{}), sessions: map[string]*capturedSession{
		identity.SessionID: {lastSeq: -1, lastEvent: time.Now().Add(-time.Hour), spoke: true},
	}}
	bridge := newCommandBridge(nil, nil, nil, commandSandboxConfig{})
	run := &execution{
		service: &Service{requests: &requestRuntime{commands: bridge}},
		request: &request{started: &serviceStart{capture: quiet}, identity: identity},
		req:     ExecuteRequest{FirstEventTimeout: time.Minute, StreamInactivityTimeout: time.Minute},
	}
	return run, bridge, identity
}

func TestRequestSilenceCountsShellCalls(t *testing.T) {
	t.Parallel()
	t.Run("quiet without commands", func(t *testing.T) {
		run, _, _ := silenceFixture(t)
		if !run.silent() {
			t.Fatal("an hour without events is silence")
		}
	})
	t.Run("quiet before its first command", func(t *testing.T) {
		run, bridge, identity := silenceFixture(t)
		if err := bridge.register(identity, &commandRegistration{}); err != nil {
			t.Fatal(err)
		}
		if !run.silent() {
			t.Fatal("a request that never ran a command is silent after an hour")
		}
	})
	t.Run("command in progress", func(t *testing.T) {
		run, bridge, identity := silenceFixture(t)
		registration := &commandRegistration{}
		if err := bridge.register(identity, registration); err != nil {
			t.Fatal(err)
		}
		bridge.shellBegan(registration)
		if run.silent() {
			t.Fatal("a request waiting on its command was taken for silence")
		}
	})
	t.Run("command just returned", func(t *testing.T) {
		run, bridge, identity := silenceFixture(t)
		registration := &commandRegistration{}
		if err := bridge.register(identity, registration); err != nil {
			t.Fatal(err)
		}
		bridge.shellBegan(registration)
		bridge.shellReturned(registration)
		if run.silent() {
			t.Fatal("the quiet after a command must count from its return")
		}
	})
	t.Run("quiet since its command returned", func(t *testing.T) {
		run, bridge, identity := silenceFixture(t)
		registration := &commandRegistration{}
		if err := bridge.register(identity, registration); err != nil {
			t.Fatal(err)
		}
		bridge.shellBegan(registration)
		bridge.shellReturned(registration)
		registration.returned = time.Now().Add(-2 * time.Minute)
		if !run.silent() {
			t.Fatal("a request quiet for longer than its limit after its command returned is silent")
		}
	})
}
