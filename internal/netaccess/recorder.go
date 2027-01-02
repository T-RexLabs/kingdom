package netaccess

import (
	"context"
	"errors"
	"sync"
)

// Outcome is what became of one host a command asked for.
type Outcome string

const (
	Reached     Outcome = "reached"
	Refused     Outcome = "refused"
	Unreachable Outcome = "unreachable"
)

// maxVisits bounds the hosts one call's record keeps besides its refusals,
// which are always kept: a command that reaches more is shown the first ones.
const maxVisits = 100

// Visit is one host and port one call asked for, with what became of it:
// reached, refused with Kingdom's reason and the entry that would allow it,
// or unreachable.
type Visit struct {
	Host     string
	Port     int
	Outcome  Outcome
	Reason   string
	Entry    string
	Requests int
}

// Recorder collects a call's visits, one per host, port and outcome, in the
// order they were first asked for. It is safe for concurrent use.
type Recorder struct {
	mu     sync.Mutex
	visits []Visit
}

// Record notes a request's outcome: reached for a nil err, refused for a
// *Refusal, unreachable otherwise.
func (r *Recorder) Record(host string, port int, err error) {
	// A request its client gave up on says nothing about the host.
	if errors.Is(err, context.Canceled) {
		return
	}
	visit := Visit{Host: requestName(host), Port: port, Outcome: Reached}
	var refusal *Refusal
	switch {
	case errors.As(err, &refusal):
		visit.Outcome, visit.Reason, visit.Entry = Refused, refusal.Reason, refusal.Entry
	case err != nil:
		visit.Outcome, visit.Reason = Unreachable, err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.visits {
		if seen := &r.visits[i]; seen.Host == visit.Host && seen.Port == visit.Port && seen.Outcome == visit.Outcome {
			seen.Requests++
			return
		}
	}
	if visit.Outcome == Refused || len(r.visits)-len(Refusals(r.visits)) < maxVisits {
		visit.Requests = 1
		r.visits = append(r.visits, visit)
	}
}

// Visits returns a copy of the visits so far.
func (r *Recorder) Visits() []Visit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Visit(nil), r.visits...)
}

// Refusals are the refused visits.
func Refusals(visits []Visit) []Visit {
	var refused []Visit
	for _, visit := range visits {
		if visit.Outcome == Refused {
			refused = append(refused, visit)
		}
	}
	return refused
}
