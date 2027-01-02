package netaccess

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRecorderKeepsOneVisitPerHostAndOutcome(t *testing.T) {
	var recorder Recorder
	recorder.Record("registry.npmjs.org", 443, nil)
	recorder.Record("registry.npmjs.org", 443, nil)
	recorder.Record("api.example.com", 443, &Refusal{Host: "api.example.com", Port: 443, Reason: "no", Entry: "api.example.com"})
	recorder.Record("missing.example", 443, unreachable("no address was found for it"))
	visits := recorder.Visits()
	want := []Visit{
		{Host: "registry.npmjs.org", Port: 443, Outcome: Reached, Requests: 2},
		{Host: "api.example.com", Port: 443, Outcome: Refused, Reason: "no", Entry: "api.example.com", Requests: 1},
		{Host: "missing.example", Port: 443, Outcome: Unreachable, Reason: "no address was found for it", Requests: 1},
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

// Every entry Kingdom suggests is one Allowed Hosts accepts, and adding it
// lets the host through: an entry that names the port wins over one that
// doesn't.
func TestSuggestedEntriesAreAcceptedAndWork(t *testing.T) {
	dialer := fakeDialer(map[string][]string{"dev.test": {"127.0.0.1"}, "docs.example.com": {"93.184.216.34"}})
	for _, tc := range []struct {
		host string
		port int
	}{
		{"localhost", 80}, {"127.0.0.1", 443}, {"169.254.169.254", 80}, {"fe80::1", 80}, {"100.100.100.200", 80},
		{"metadata.google.internal", 80}, {"0.0.0.0", 80}, {"224.0.0.1", 80}, {"127.1", 80}, {"0x7f000001", 80},
		{"foo_bar.example.com", 443}, {"bücher.de", 443}, {"docs.example.com", 443}, {"dev.test", 5173},
	} {
		policy := Policy{Level: Limited}
		for range 3 {
			_, _, err := dialer.Resolve(context.Background(), policy, tc.host, tc.port)
			var refusal *Refusal
			if !errors.As(err, &refusal) || refusal.Entry == "" {
				break
			}
			entry, parseErr := ParseHost(refusal.Entry)
			if parseErr != nil || entry.String() != refusal.Entry {
				t.Fatalf("%s:%d suggested %q, which Allowed Hosts refuses: %v", tc.host, tc.port, refusal.Entry, parseErr)
			}
			policy.Allowed = append(policy.Allowed, entry)
		}
		if _, _, err := dialer.Resolve(context.Background(), policy, tc.host, tc.port); err == nil {
			continue
		} else if errors.As(err, new(*Refusal)) && (tc.host == "docs.example.com" || tc.host == "dev.test") {
			t.Errorf("%s:%d is still refused after adding every suggested entry: %v", tc.host, tc.port, err)
		}
	}
}

func TestRecorderKeepsEveryRefusalAndSkipsACancelledRequest(t *testing.T) {
	var recorder Recorder
	for i := range maxVisits {
		recorder.Record(fmt.Sprintf("host%d.example", i), 443, nil)
	}
	recorder.Record("late.example", 443, &Refusal{Host: "late.example", Port: 443, Reason: "no"})
	recorder.Record("gone.example", 443, context.Canceled)
	visits := recorder.Visits()
	if refused := Refusals(visits); len(refused) != 1 || refused[0].Host != "late.example" {
		t.Fatalf("a refusal past the cap was dropped: %+v", refused)
	}
	for _, visit := range visits {
		if visit.Host == "gone.example" {
			t.Fatal("a request its client gave up on was recorded")
		}
	}
}

func TestUnreachableReasonsReadAsSentences(t *testing.T) {
	var recorder Recorder
	_, _, err := fakeDialer(nil).Resolve(context.Background(), Policy{Level: Full}, "missing.example", 443)
	recorder.Record("missing.example", 443, err)
	if visits := recorder.Visits(); len(visits) != 1 || visits[0].Reason != "no address was found for it" {
		t.Fatalf("unreachable reason = %+v", visits)
	}
}

func TestFindPrefersARefusal(t *testing.T) {
	var recorder Recorder
	recorder.Record("Docs.Example.com", 443, nil)
	recorder.Record("docs.example.com", 443, &Refusal{Host: "docs.example.com", Port: 443, Reason: "no"})
	recorder.Record("127.0.0.1", 3000, nil)
	if visit, ok := recorder.Find("docs.example.com", 443); !ok || visit.Outcome != Refused {
		t.Fatalf("Find = %+v %v, want the refusal", visit, ok)
	}
	if visit, ok := recorder.Find("localhost", 3000); !ok || visit.Outcome != Reached {
		t.Fatalf("Find(localhost) = %+v %v", visit, ok)
	}
	if _, ok := recorder.Find("other.example", 443); ok {
		t.Fatal("found a host nothing asked for")
	}
}

func TestRefusalNoticeStatesEachRefusalOnce(t *testing.T) {
	if got := RefusalNotice(nil); got != "" {
		t.Fatalf("no refusals gave %q", got)
	}
	visits := []Visit{
		{Host: "registry.npmjs.org", Port: 443, Outcome: Reached, Requests: 3},
		{Host: "api.example.com", Port: 443, Outcome: Refused, Reason: "it isn't in Allowed Hosts, and this run's Internet Access is Limited", Requests: 2},
	}
	want := "Kingdom refused api.example.com:443: it isn't in Allowed Hosts, and this run's Internet Access is Limited."
	if got := RefusalNotice(visits); got != want {
		t.Fatalf("RefusalNotice = %q, want %q", got, want)
	}
	var many []Visit
	for i := range 8 {
		many = append(many, Visit{Host: fmt.Sprintf("host%d.example", i), Port: 443, Outcome: Refused, Reason: "no"})
	}
	if got := RefusalNotice(many); strings.Count(got, "Kingdom refused host") != 5 || !strings.HasSuffix(got, "Kingdom refused 3 more hosts.") {
		t.Fatalf("many refusals = %q", got)
	}
}
