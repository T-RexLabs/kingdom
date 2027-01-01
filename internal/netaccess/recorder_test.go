package netaccess

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestRecorderKeepsOneVisitPerHostAndOutcome(t *testing.T) {
	var recorder Recorder
	recorder.Record("registry.npmjs.org", 443, nil)
	recorder.Record("registry.npmjs.org", 443, nil)
	recorder.Record("api.example.com", 443, &Refusal{Host: "api.example.com", Port: 443, Reason: "no", Entry: "api.example.com"})
	recorder.Record("missing.example", 443, fmt.Errorf("missing.example could not be found: %w", ErrUnreachable))
	visits := recorder.Visits()
	want := []Visit{
		{Host: "registry.npmjs.org", Port: 443, Outcome: Reached, Requests: 2},
		{Host: "api.example.com", Port: 443, Outcome: Refused, Reason: "no", Entry: "api.example.com", Requests: 1},
		{Host: "missing.example", Port: 443, Outcome: Unreachable, Reason: "missing.example could not be found: could not be reached", Requests: 1},
	}
	if len(visits) != len(want) {
		t.Fatalf("visits = %+v", visits)
	}
	for i := range want {
		if visits[i] != want[i] {
			t.Errorf("visit %d = %+v, want %+v", i, visits[i], want[i])
		}
	}
	if refused := Refusals(visits); len(refused) != 1 || refused[0].Host != "api.example.com" {
		t.Fatalf("Refusals = %+v", refused)
	}
}

func TestRecorderIsBounded(t *testing.T) {
	var recorder Recorder
	for i := range maxVisits + 10 {
		recorder.Record(fmt.Sprintf("host%d.example", i), 443, nil)
	}
	if got := len(recorder.Visits()); got != maxVisits {
		t.Fatalf("kept %d visits, want %d", got, maxVisits)
	}
}

func TestRefusalsSayWhichEntryWouldAllowThem(t *testing.T) {
	dialer := fakeDialer(map[string][]string{"wiki.internal": {"10.0.0.5"}, "dev.test": {"127.0.0.1"}})
	for _, tc := range []struct {
		policy Policy
		host   string
		port   int
		entry  string
	}{
		{Policy{Level: Limited}, "docs.example.com", 443, "docs.example.com"},
		{Policy{Level: Limited}, "93.184.216.34", 443, "93.184.216.34"},
		{Policy{Level: Full}, "localhost", 3000, "localhost:3000"},
		{Policy{Level: Full}, "wiki.internal", 80, "wiki.internal"},
		{Policy{Level: Full}, "dev.test", 5173, "dev.test:5173"},
		{Policy{Level: Off}, "docs.example.com", 443, ""},
		{Policy{Level: Full, KingdomPorts: []int{47991}}, "localhost", 47991, ""},
		{Policy{Level: Full}, "169.254.169.254", 80, ""},
	} {
		_, _, err := dialer.Resolve(context.Background(), tc.policy, tc.host, tc.port)
		var refusal *Refusal
		if !errors.As(err, &refusal) || refusal.Entry != tc.entry {
			t.Errorf("%s %s:%d refused with entry %+v, want %q", tc.policy.Level, tc.host, tc.port, refusal, tc.entry)
		}
	}
}
