package netaccess

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
)

// Outcome is what became of one host a command or page asked for.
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

// Recorder collects visits, one per host, port and outcome, in the order
// they were first asked for. It also keeps its recent requests in order, so
// one call of a longer-lived client, such as a page call in a browser, reads
// only what happened since its Mark. It is safe for concurrent use.
type Recorder struct {
	mu     sync.Mutex
	visits []Visit
	recent []event
	seq    uint64
}

// event is one request's outcome, numbered in the order it was recorded.
type event struct {
	seq   uint64
	visit Visit
}

// maxRecent bounds the requests a Recorder keeps in order.
const maxRecent = 4096

// Record notes a request's outcome: reached for a nil err, refused for a
// *Refusal, unreachable otherwise.
func (r *Recorder) Record(host string, port int, err error) {
	// A request its client gave up on says nothing about the host.
	if errors.Is(err, context.Canceled) {
		return
	}
	visit := Visit{Host: RequestName(host), Port: port, Outcome: Reached}
	var refusal *Refusal
	switch {
	case errors.As(err, &refusal):
		visit.Outcome, visit.Reason, visit.Entry = Refused, refusal.Reason, refusal.Entry
	case err != nil:
		visit.Outcome, visit.Reason = Unreachable, err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	r.recent = append(r.recent, event{seq: r.seq, visit: visit})
	if len(r.recent) > maxRecent {
		r.recent = r.recent[len(r.recent)-maxRecent:]
	}
	r.visits = merge(r.visits, visit)
}

// merge adds visit to visits, counting it with an earlier one of the same
// host, port and outcome. Refusals are always kept; other hosts up to
// maxVisits.
func merge(visits []Visit, visit Visit) []Visit {
	for i := range visits {
		if seen := &visits[i]; seen.Host == visit.Host && seen.Port == visit.Port && seen.Outcome == visit.Outcome {
			seen.Requests++
			return visits
		}
	}
	if visit.Outcome == Refused || len(visits)-len(Refusals(visits)) < maxVisits {
		visit.Requests = 1
		visits = append(visits, visit)
	}
	return visits
}

// Mark is where a call starts reading.
func (r *Recorder) Mark() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// Since returns the visits recorded after mark.
func (r *Recorder) Since(mark uint64) []Visit {
	r.mu.Lock()
	defer r.mu.Unlock()
	var visits []Visit
	for _, recorded := range r.recent {
		if recorded.seq > mark {
			visits = merge(visits, recorded.visit)
		}
	}
	return visits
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

// maxNotices bounds the hosts a notice names one by one.
const maxNotices = 5

// NetworkNotice states each host Kingdom refused or couldn't reach, for the
// agent that asked, since a tool or page that meets a proxy refusal rarely
// says why.
func NetworkNotice(visits []Visit) string {
	var lines []string
	unnamed := 0
	for _, visit := range visits {
		var line string
		switch visit.Outcome {
		case Refused:
			line = (&Refusal{Host: visit.Host, Port: visit.Port, Reason: visit.Reason}).Error() + "."
		case Unreachable:
			line = fmt.Sprintf("Kingdom couldn't reach %s: %s.", net.JoinHostPort(visit.Host, strconv.Itoa(visit.Port)), visit.Reason)
		default:
			continue
		}
		if len(lines) == maxNotices {
			unnamed++
			continue
		}
		lines = append(lines, line)
	}
	if unnamed > 0 {
		lines = append(lines, fmt.Sprintf("Kingdom refused or couldn't reach %d more hosts.", unnamed))
	}
	return strings.Join(lines, " ")
}
