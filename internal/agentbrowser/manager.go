// Package agentbrowser gives a run's agents a browser to look at the pages
// their work forms: the run's live app and its showcases. Each run gets at
// most one browser, started at its agents' first page call and stopped when
// no one used it for a while or the run ends; each agent works in a tab of
// its own. The browser runs inside the process guardian's OS sandbox and
// reaches only its run's preview and Kingdom's showcases, through a proxy of
// its own.
package agentbrowser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kingdom/internal/browserruntime"
	"kingdom/internal/netaccess"
	"kingdom/internal/preview"
	"kingdom/internal/processguardian"
	"kingdom/internal/showcase"
)

// Previews start and report runs' live apps.
type Previews interface {
	// Serve returns once the run's preview answers, starting it if needed.
	Serve(ctx context.Context, runID string) (preview.Status, error)
	// Origin is the address of the run's preview front, or empty while it
	// has none. The proxy asks for it at every request.
	Origin(runID string) string
}

// Showcases lists the pages a run's agents published.
type Showcases interface {
	ForRun(ctx context.Context, runID string) ([]showcase.Showcase, error)
}

// Owner is whose page a tab is: an agent's attempt in a run, or one turn of
// the planner chat, which may look at any run.
type Owner struct {
	Kind OwnerKind
	ID   string
}

// OwnerKind says what an Owner's ID names.
type OwnerKind string

const (
	OwnerAttempt OwnerKind = "attempt"
	OwnerPlanner OwnerKind = "planner"
)

// Owners tell the manager whose pages are still in use.
type Owners interface {
	// Active reports whether the attempt or the planner turn is still at
	// work.
	Active(ctx context.Context, owner Owner) (bool, error)
}

// Executables hand out the installed browser, installing it first if needed,
// and say where its install is.
type Executables interface {
	Executable(ctx context.Context) (string, error)
	State() (InstallState, error)
}

// Config is what a Manager needs.
type Config struct {
	DB *sql.DB
	// Runner starts browsers under the process guardian.
	Runner              *processguardian.Runner
	GuardianRuntimeRoot string
	// StateRoot holds each browser's profile, home and scratch.
	StateRoot   string
	Browsers    Executables
	Previews    Previews
	Showcases   Showcases
	Owners      Owners
	IdleTimeout time.Duration
	// ShowcaseOrigin is Kingdom's showcase listener, such as
	// http://localhost:47101.
	ShowcaseOrigin string
	// Network is what a browser's pages may reach besides Kingdom's own: its
	// run's or planning session's Internet Access and the Allowed Hosts.
	Network func(ctx context.Context, scope Scope) (netaccess.Policy, error)
	Now     func() time.Time
	NewID   func() string
}

// Manager runs at most one browser per run. A browser runs while a page in
// it is used or watched, whether or not its run goes on: the planner looks at
// finished runs too.
type Manager struct {
	cfg Config

	mu       sync.Mutex
	browsers map[Scope]*runBrowser
	// pages are the runs whose browsers hold each owner's page. An owner has
	// one page, in one run's browser at a time.
	pages map[Owner]Scope
	// launching are the instances being started, whose folders recovery
	// must leave alone before they are recorded.
	launching map[string]bool
	closed    bool
}

// NewManager makes a manager. No browser runs until an agent opens a page.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.DB == nil || cfg.Runner == nil || cfg.Browsers == nil || cfg.Previews == nil || cfg.Showcases == nil || cfg.Owners == nil || cfg.Network == nil || cfg.Now == nil || cfg.NewID == nil {
		return nil, errors.New("browser manager needs its database, runner, browsers, previews, showcases, owners, network, clock and ids")
	}
	if strings.TrimSpace(cfg.StateRoot) == "" || strings.TrimSpace(cfg.GuardianRuntimeRoot) == "" || cfg.IdleTimeout <= 0 {
		return nil, errors.New("browser manager needs its folders and idle timeout")
	}
	if _, err := hostOf(cfg.ShowcaseOrigin); err != nil {
		return nil, fmt.Errorf("browser manager needs the showcase listener's origin: %w", err)
	}
	return &Manager{cfg: cfg, browsers: map[Scope]*runBrowser{}, pages: map[Owner]Scope{}, launching: map[string]bool{}}, nil
}

// runBrowser is one run's browser: the one running now, if any, and its
// owners' tabs, which outlive a restart.
type runBrowser struct {
	scope Scope
	// ops lets one launch or stop change the browser at a time.
	ops sync.Mutex

	mu      sync.Mutex
	session *session
	tabs    map[Owner]*agentTab
	// busy counts page calls and viewers in progress; the browser never
	// idles or is forgotten under one.
	busy int
	idle *idleTimer
}

// idleTimer is one arming of a browser's idle stop; a stop that fires for an
// arming since replaced does nothing.
type idleTimer struct{ timer *time.Timer }

// session is one launch of a run's browser.
type session struct {
	browser *browserruntime.Browser
	egress  *egress
	record  instance
	// ended closes once the browser is proven stopped and its record and
	// folder are dealt with.
	ended chan struct{}
}

// acquireLocked returns the run's browser with a page call marked in
// progress, so the sweep neither stops nor forgets it until end. The caller
// holds the manager's lock, which the sweep forgets browsers under.
func (m *Manager) acquireLocked(scope Scope) (*runBrowser, error) {
	if m.closed {
		return nil, errors.New("Kingdom is shutting down")
	}
	b := m.browsers[scope]
	if b == nil {
		b = &runBrowser{scope: scope, tabs: map[Owner]*agentTab{}}
		m.browsers[scope] = b
	}
	b.begin()
	return b, nil
}

// begin marks a page call in progress, so the browser does not idle under it.
func (b *runBrowser) begin() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy++
	if b.idle != nil {
		b.idle.timer.Stop()
		b.idle = nil
	}
}

// end marks a page call done, and arms the idle stop once none is left.
func (m *Manager) end(b *runBrowser) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy--
	m.armIdleLocked(b)
}

func (m *Manager) armIdleLocked(b *runBrowser) {
	if b.busy > 0 || b.session == nil || b.idle != nil {
		return
	}
	idle := &idleTimer{}
	idle.timer = time.AfterFunc(m.cfg.IdleTimeout, func() { m.stopIdle(b, idle) })
	b.idle = idle
}

// stopIdle stops a browser that no page call used for the idle timeout. Its
// tabs keep their addresses, so the next call reopens them.
func (m *Manager) stopIdle(b *runBrowser, timer *idleTimer) {
	b.ops.Lock()
	defer b.ops.Unlock()
	b.mu.Lock()
	idle := b.idle == timer && b.busy == 0
	s := b.session
	b.mu.Unlock()
	if !idle || s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := m.stopSession(ctx, s); err != nil {
		slog.Warn("stopping an idle browser deferred", "scope", b.scope, "error", err)
	}
}

// running returns the run's browser, launching it if none runs. The caller
// holds a page call in progress.
func (m *Manager) running(ctx context.Context, b *runBrowser) (*session, error) {
	// Waiting for the install needs no browser state, so it holds no lock:
	// stopping Kingdom, the sweep and the idle stop never wait behind it.
	executable, err := m.executable(ctx)
	if err != nil {
		return nil, err
	}
	b.ops.Lock()
	defer b.ops.Unlock()
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s != nil {
		select {
		case <-s.browser.Done():
			// The browser died, as in a crash, and watch has not dealt with
			// its end yet: wait for that, then start a new one.
			select {
			case <-s.ended:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return s, nil
		}
	}
	s, err = m.launch(ctx, b, executable)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.session = s
	b.mu.Unlock()
	go m.watch(b, s)
	return s, nil
}

// launchTimeout bounds a launch, which goes on if the page call that asked
// for it ends: an abandoned launch would leave its record to recovery.
const launchTimeout = time.Minute

// executable is the installed browser, waited for within ctx.
func (m *Manager) executable(ctx context.Context) (string, error) {
	executable, err := m.cfg.Browsers.Executable(ctx)
	if err != nil && ctx.Err() != nil {
		// The first install downloads the browser, which can outlast a
		// call on a slow network; the install goes on without the call.
		return "", errors.New("the browser is still being installed; call the page tool again in a minute")
	}
	return executable, err
}

func (m *Manager) launch(ctx context.Context, b *runBrowser, executable string) (*session, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchTimeout)
	defer cancel()
	id := m.cfg.NewID()
	if !m.beginLaunch(id) {
		return nil, errors.New("Kingdom is shutting down")
	}
	defer m.endLaunch(id)
	out, err := openEgress(ctx, m.destinations(b.scope), func() (netaccess.Policy, error) {
		return m.cfg.Network(context.Background(), b.scope)
	})
	if err != nil {
		return nil, err
	}
	record := instance{id: id, scope: b.scope, stateDir: filepath.Join(m.cfg.StateRoot, id)}
	launcher := browserruntime.Launcher{Runner: m.cfg.Runner, Executable: executable}
	browser, err := launcher.Launch(ctx, browserruntime.Options{
		Dir:   record.stateDir,
		Proxy: out.grant(),
		Persist: func(ctx context.Context, ownership processguardian.Ownership) error {
			ownership.QuiescenceCapability = ""
			encoded, err := json.Marshal(ownership)
			if err != nil {
				return err
			}
			record.guardID, record.ownershipJSON = ownership.GuardID, string(encoded)
			return registerInstance(ctx, m.cfg.DB, record, m.cfg.Now())
		},
	})
	if err != nil {
		out.close()
		// A recorded browser's folder goes with its record, once recovery
		// proves it stopped.
		if record.guardID == "" {
			_ = os.RemoveAll(record.stateDir)
		}
		return nil, fmt.Errorf("start the browser: %w", err)
	}
	return &session{browser: browser, egress: out, record: record, ended: make(chan struct{})}, nil
}

// watch waits for the browser's end, however it comes: a stop Kingdom asked
// for or a crash. It closes the record with the guardian's proof and lets go
// of the proxy and the folder; the next page call starts a new browser.
func (m *Manager) watch(b *runBrowser, s *session) {
	<-s.browser.Done()
	b.mu.Lock()
	if b.session == s {
		b.session = nil
	}
	if b.idle != nil {
		b.idle.timer.Stop()
		b.idle = nil
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := s.browser.Stop(ctx)
	s.egress.close()
	if err == nil && result.Quiescent && result.EvidenceJSON != "" {
		if err := closeInstance(ctx, m.cfg.DB, s.record.id, closedByGuardian, m.cfg.Now()); err != nil {
			slog.Warn("browser closure deferred to recovery", "instance_id", s.record.id, "error", err)
		} else {
			m.removeClosed(s.record, result.EvidenceJSON)
		}
	}
	close(s.ended)
}

// stopSession stops a browser and waits until watch has dealt with its end.
func (m *Manager) stopSession(ctx context.Context, s *session) error {
	if _, err := s.browser.Stop(ctx); err != nil {
		return fmt.Errorf("stop the browser: %w", err)
	}
	select {
	case <-s.ended:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// destinations are Kingdom's own addresses a browser's pages reach directly:
// the showcase listener, and a run's preview front once it has one.
func (m *Manager) destinations(scope Scope) destinations {
	showcases, _ := hostOf(m.cfg.ShowcaseOrigin)
	return func() map[string]bool {
		allowed := map[string]bool{showcases: true}
		if scope.RunID == "" {
			return allowed
		}
		if front, err := hostOf(m.cfg.Previews.Origin(scope.RunID)); err == nil {
			allowed[front] = true
		}
		return allowed
	}
}

// hostOf returns the "localhost:port" host of a Kingdom origin on localhost.
func hostOf(origin string) (string, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "localhost" || parsed.Port() == "" {
		return "", fmt.Errorf("%q is not an http address on localhost", origin)
	}
	return strings.ToLower(parsed.Host), nil
}

func (m *Manager) beginLaunch(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.launching[id] = true
	return true
}

func (m *Manager) endLaunch(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.launching, id)
}

// removeClosed removes a closed browser's evidence, as the guardian wrote it,
// and its folder.
func (m *Manager) removeClosed(record instance, evidence string) {
	if evidence != "" {
		if err := processguardian.RemoveQuiescenceEvidence(m.cfg.GuardianRuntimeRoot, record.guardID, evidence); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("browser stop evidence cleanup deferred", "instance_id", record.id, "error", err)
		}
	}
	if err := os.RemoveAll(record.stateDir); err != nil {
		slog.Warn("browser folder cleanup deferred", "instance_id", record.id, "error", err)
	}
}

// Close stops every browser. Browsers that do not stop within ctx are left
// to their guardians, which stop them once Kingdom is gone, and to recovery
// at the next start.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	browsers := make([]*runBrowser, 0, len(m.browsers))
	for _, b := range m.browsers {
		browsers = append(browsers, b)
	}
	m.mu.Unlock()
	var stopErr error
	for _, b := range browsers {
		b.ops.Lock()
		b.mu.Lock()
		s := b.session
		b.mu.Unlock()
		if s != nil {
			stopErr = errors.Join(stopErr, m.stopSession(ctx, s))
		}
		b.ops.Unlock()
	}
	return stopErr
}
