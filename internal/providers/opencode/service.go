package opencode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
)

// ServiceConfig describes Kingdom's dedicated OpenCode server. It uses the
// user's OpenCode logins and provider settings and none of their other
// OpenCode configuration.
type ServiceConfig struct {
	BinaryPath  string
	WorkDir     string
	RuntimeRoot string
	// Env replaces the inherited environment when non-nil. It allows isolated
	// installations and fixtures without changing the host's account stores.
	Env []string
	// Requests is the canonical authority every managed request and server
	// instance is recorded through.
	Requests *providerrequest.Authority
	// ShellToolchainRoots are operator-approved, read-only tool directories.
	ShellToolchainRoots []string
	// ShellProtectedPaths add Kingdom-owned paths to the shell deny policy.
	ShellProtectedPaths []string
	// RunHomesRoot holds every project's run homes, normally
	// processguardian.RunHomesRoot. This project's homes go in its own folder
	// there, and starting the service removes those of removed projects.
	RunHomesRoot string
	// Sessions is the ledger of the OpenCode sessions Kingdom created. The
	// service deletes those Kingdom can no longer continue.
	Sessions SessionLedger
}

// The server's guardian sends SIGTERM, then SIGKILL after serviceCancelGrace,
// and gives the process tree serviceCancelForce to exit before it writes the
// durable proof that the server stopped.
const (
	serviceCancelGrace = time.Second
	serviceCancelForce = time.Second
	// serviceProofAllowance covers closing the gateway, writing and syncing the
	// guardian's proof, and recording the stop. A stop takes well under a second
	// at idle and up to a few seconds with every core busy.
	serviceProofAllowance = 13 * time.Second
)

// ServiceStopBudget is the longest a stop of the server may take. It is a
// backstop for a stuck guardian, not the expected time: only a stop that never
// proves itself reaches it.
const ServiceStopBudget = serviceCancelGrace + serviceCancelForce + serviceProofAllowance

// Service owns one lazily started server. Consumers borrow its client; only
// the service assembly closes the server, after its consumers have drained.
// Stopping this process does not settle any managed model or workspace effect.
type Service struct {
	binaryPath string
	workDir    string
	env        []string
	runner     GuardianRunner
	probeShell func(context.Context, bool) error
	// guardianRoot holds the durable stop evidence of the guardians this
	// service starts.
	guardianRoot string
	// runHomes is where the shared homes of this project's runs are created.
	runHomes string
	// homeSweep removes the run homes of removed projects.
	homeSweep sync.WaitGroup
	// sessionSweep deletes the sessions Kingdom can no longer continue, woken
	// by serverReady when a server becomes ready.
	sessionSweep sync.WaitGroup
	serverReady  chan struct{}
	startLimit   time.Duration
	stopBudget   time.Duration
	ctx          context.Context
	cancel       context.CancelFunc

	requests *requestRuntime

	mu      sync.Mutex
	closed  bool
	attempt *serviceStart
}

type serviceStart struct {
	done       chan struct{}
	client     *Client
	process    *serviceProcess
	instanceID string
	capture    *capture
	err        error
}

type serviceProcess struct {
	handle processguardian.Handle
	done   chan struct{}
	result processguardian.Result
	err    error
}

func NewService(cfg ServiceConfig) (*Service, error) {
	binaryPath := strings.TrimSpace(cfg.BinaryPath)
	if binaryPath == "" {
		binaryPath = "opencode"
	}
	workDir := strings.TrimSpace(cfg.WorkDir)
	if workDir == "" {
		return nil, fmt.Errorf("OpenCode service working directory is required")
	}
	if cfg.Requests == nil || cfg.Sessions == nil || strings.TrimSpace(cfg.RuntimeRoot) == "" || !filepath.IsAbs(cfg.RunHomesRoot) {
		return nil, fmt.Errorf("OpenCode service request authority, session ledger, runtime root and run homes folder are required")
	}
	// Run homes name their project's runtime root, which must not depend on
	// the working directory.
	runtimeRoot, err := filepath.Abs(cfg.RuntimeRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve OpenCode service runtime root: %w", err)
	}
	workDir, err = filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve OpenCode service working directory: %w", err)
	}
	if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("OpenCode service working directory must be a directory")
	}
	workDir, err = filepath.EvalSymlinks(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve OpenCode service working directory symlinks: %w", err)
	}
	inherited := cfg.Env
	if inherited == nil {
		inherited = os.Environ()
	}
	if err := installPlugin(servicePluginDirectory(runtimeRoot)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(serviceConfigDirectory(runtimeRoot), 0o700); err != nil {
		return nil, fmt.Errorf("create OpenCode service configuration directory: %w", err)
	}
	env, err := serviceEnvironment(inherited, workDir, runtimeRoot)
	if err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve trusted Kingdom executable: %w", err)
	}
	trustedPaths := []string{executable}
	if path, err := exec.LookPath(binaryPath); err == nil {
		trustedPaths = append(trustedPaths, path)
	}
	// The server no longer reads the user's own OpenCode folders, but shells
	// must still not reach them.
	servicePaths, err := openCodeGlobalPaths(inherited, workDir)
	if err != nil {
		return nil, err
	}
	protectedPaths := append(slices.Clone(cfg.ShellProtectedPaths), runtimeRoot)
	protectedPaths = append(protectedPaths, servicePaths...)
	sandbox, err := newCommandSandboxConfig(cfg.ShellToolchainRoots, protectedPaths)
	if err != nil {
		return nil, fmt.Errorf("configure required shell sandbox: %w", err)
	}
	sandbox.runtimeRoot = runtimeRoot
	sandbox.tools, sandbox.languages, sandbox.home = discoverShellTools(inherited, append(protectedPaths, workDir))
	trustedPaths = append(trustedPaths, servicePaths...)
	for _, path := range trustedPaths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve trusted service path: %w", err)
		}
		sandbox.trustedServicePaths = append(sandbox.trustedServicePaths, absolute)
		canonical, err := resolveSandboxPath(absolute)
		if err != nil {
			return nil, fmt.Errorf("resolve trusted service path %q: %w", absolute, err)
		}
		if canonical != absolute {
			sandbox.trustedServicePaths = append(sandbox.trustedServicePaths, canonical)
		}
	}
	runner, err := processguardian.NewRunner(processguardian.Config{RuntimeRoot: runtimeRoot, CancelGrace: serviceCancelGrace, CancelForce: serviceCancelForce})
	if err != nil {
		return nil, fmt.Errorf("initialize OpenCode service guardian: %w", err)
	}
	// Requests end with the process that prepared them, so the scratch
	// directories an earlier process left are no longer held by any request.
	if err := processguardian.ReleaseStaleShellScratch(context.Background(), runtimeRoot); err != nil {
		slog.Warn("stale shell scratch cleanup deferred", "error", err)
	}
	// The sandbox denies protected paths after it grants a run's home.
	for _, protected := range sandbox.protectedPaths {
		if overlaps, err := sandboxPathsOverlap(cfg.RunHomesRoot, protected); err != nil || overlaps {
			return nil, fmt.Errorf("configure required shell sandbox: the folder of runs' shell homes %q overlaps protected path %q", cfg.RunHomesRoot, protected)
		}
	}
	runHomes, err := processguardian.ProjectRunHomes(runtimeRoot, cfg.RunHomesRoot)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{binaryPath: binaryPath, workDir: workDir, env: env, runner: runner, probeShell: runner.ProbeSandboxMode, guardianRoot: runtimeRoot, runHomes: runHomes, serverReady: make(chan struct{}, 1), startLimit: 20 * time.Second, stopBudget: ServiceStopBudget, ctx: ctx, cancel: cancel}
	if s.requests, err = newRequestRuntime(cfg.Requests, runner, env, runtimeRoot, sandbox); err != nil {
		cancel()
		return nil, err
	}
	// Homes can hold gigabytes, so those of removed projects go in the
	// background. Close stops the sweep before its next folder; a removal cut
	// short finishes at the next start.
	s.homeSweep.Go(func() {
		if err := processguardian.SweepRunHomes(s.ctx, cfg.RunHomesRoot); err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("run homes sweep deferred", "error", err)
		}
	})
	s.sessionSweep.Go(func() { s.sweepSessions(cfg.Sessions) })
	return s, nil
}

// ServerSandbox is the sandbox an agent's shell has in workspace, for a
// server Kingdom runs in directory there, such as a run's preview: the same toolchains
// and protected paths, its own scratch and home, and no network.
func (s *Service) ServerSandbox(ctx context.Context, workspace, directory, scratch, home string) (processguardian.SandboxSpec, error) {
	return s.requests.commands.sandbox.serverSandbox(ctx, workspace, directory, scratch, home)
}

// SetupSandbox is the sandbox for installing a run's dependencies in
// workspace: an agent shell's, running in directory, with the network of the
// run's building node, its own scratch and home. close ends the command's
// broker once the install's result is known.
func (s *Service) SetupSandbox(ctx context.Context, runID, workspace, directory, scratch, home string) (processguardian.SandboxSpec, func(processguardian.Result), error) {
	network, err := s.requests.authority.RunSetupNetwork(ctx, runID)
	if err != nil {
		return processguardian.SandboxSpec{}, nil, err
	}
	sandbox, err := s.requests.commands.sandbox.kingdomCommandSandbox(ctx, network, workspace, directory, scratch, home)
	if err != nil {
		return processguardian.SandboxSpec{}, nil, err
	}
	return sandbox.spec, sandbox.close, nil
}

// HoldFolder takes folder's gate alone: it waits for the agent commands that
// run there and keeps new ones waiting until release.
func (s *Service) HoldFolder(ctx context.Context, folder string) (func(), error) {
	return s.requests.commands.gates.Hold(ctx, folder)
}

// ServiceRuntimeRoot is where the service keeps its plugin, spool and the
// durable stop evidence of its guardians. The runtime must read evidence from
// the same root, so both assemble it from here.
func ServiceRuntimeRoot(runtimeDir string) string {
	return filepath.Join(runtimeDir, "opencode-service")
}

// registerInstance is the guardian's durable launch gate for the server: the
// instance is recorded before the server runs, so a crash never leaves one
// running unrecorded, and its guardian publishes durable stop evidence.
func (s *Service) registerInstance(instanceID string) processguardian.PersistOwnership {
	return func(ctx context.Context, ownership processguardian.Ownership) error {
		// The capability authorizes the stop evidence and is never stored.
		ownership.QuiescenceCapability = ""
		raw, err := json.Marshal(ownership)
		if err != nil {
			return err
		}
		return s.requests.authority.RegisterServerInstance(ctx, providerrequest.ServerInstance{ID: instanceID, GuardID: ownership.GuardID, OwnershipJSON: string(raw)})
	}
}

// closeInstance records a server's proven stop, so the effects it can no longer
// perform stop being owed, and removes the evidence that proved it. It runs
// inside the stop that Close waits for, so the stop budget bounds it.
func (s *Service) closeInstance(instanceID string, result processguardian.Result) {
	if instanceID == "" || !result.Quiescent || result.EvidenceSHA256 == "" {
		return
	}
	if err := s.requests.authority.CloseServerInstance(context.Background(), instanceID, providerrequest.ClosedByGuardian); err != nil {
		slog.Warn("OpenCode server stop could not be recorded", "instance_id", instanceID, "error", err)
		return
	}
	if err := processguardian.RemoveQuiescenceEvidence(s.guardianRoot, result.GuardID, result.EvidenceJSON); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("OpenCode server stop evidence cleanup deferred", "instance_id", instanceID, "error", err)
	}
}

// ServePages lets page tool calls run in runs' browsers, and the planner's
// run tools look at the project's runs. Both belong to Kingdom's runtime,
// which starts after this service, so they are handed over once it is built;
// until then such a call fails.
func (s *Service) ServePages(pages PageTools, runs RunLooks) {
	s.requests.gateway.servePages(pages, runs)
}

// Client collapses concurrent starts. A caller's cancellation stops its wait,
// not another caller's shared startup. Failed starts can be retried only after
// the previous guarded process has demonstrably stopped.
func (s *Service) Client(ctx context.Context) (*Client, error) {
	started, err := s.ready(ctx)
	if err != nil {
		return nil, err
	}
	return started.client, nil
}

// ready returns the running server, starting it when needed.
func (s *Service) ready(ctx context.Context) (*serviceStart, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, fmt.Errorf("OpenCode service is closed")
	}
	attempt := s.attempt
	if attempt != nil {
		select {
		case <-attempt.done:
			if attempt.err == nil && attempt.process != nil {
				select {
				case <-attempt.process.done:
					attempt.err = fmt.Errorf("OpenCode service stopped unexpectedly")
				default:
				}
			}
			if attempt.err == nil && s.captureBrokenWhileIdle(attempt) {
				attempt.err = errors.Join(fmt.Errorf("OpenCode event capture was lost"), s.retireServer(attempt))
			}
			if attempt.err != nil && serviceProcessStopped(attempt.process) {
				if attempt.client != nil {
					attempt.client.CloseIdleConnections()
				}
				attempt = nil
			}
		default:
		}
	}
	if attempt == nil {
		attempt = &serviceStart{done: make(chan struct{})}
		s.attempt = attempt
		go s.start(attempt)
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-attempt.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return nil, fmt.Errorf("OpenCode service is closed")
		}
		return attempt, attempt.err
	}
}

// Models uses the same provider configuration and location as this service.
func (s *Service) Models(ctx context.Context) ([]Model, error) {
	client, err := s.Client(ctx)
	if err != nil {
		return nil, err
	}
	return client.Models(ctx, s.workDir)
}

func serviceProcessStopped(process *serviceProcess) bool {
	if process == nil {
		return true
	}
	select {
	case <-process.done:
		return process.result.Quiescent
	default:
		return false
	}
}

func (s *Service) start(attempt *serviceStart) {
	ctx, cancel := context.WithTimeout(s.ctx, s.startLimit)
	defer cancel()
	client, process, err := s.launch(ctx, attempt)
	if err != nil && process != nil {
		cleanupCtx, stop := context.WithTimeout(context.Background(), s.stopBudget)
		err = errors.Join(err, stopServiceProcess(cleanupCtx, process))
		stop()
	}
	s.mu.Lock()
	attempt.client, attempt.process, attempt.err = client, process, err
	close(attempt.done)
	s.mu.Unlock()
	if err == nil {
		select {
		case s.serverReady <- struct{}{}:
		default:
		}
	}
}

func (s *Service) launch(ctx context.Context, attempt *serviceStart) (*Client, *serviceProcess, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, nil, fmt.Errorf("generate OpenCode service credential: %w", err)
	}
	password := hex.EncodeToString(secret[:])
	env := replaceServiceEnv(s.env, "OPENCODE_SERVER_PASSWORD", password)
	// Both public aliases may be inherited; give this server exactly one
	// explicit credential so OpenCode never prints a generated password.
	env = replaceServiceEnv(env, "OPENCODE_PASSWORD", password)
	attempt.instanceID = "svc_" + hex.EncodeToString(secret[:8])
	env = s.requests.environment(env, attempt.instanceID)
	handle, err := s.runner.Start(ctx, processguardian.Command{Path: s.binaryPath, Args: []string{"serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0"}, Dir: s.workDir, Env: env}, s.registerInstance(attempt.instanceID))
	if err != nil {
		var launchErr *processguardian.LaunchError
		if errors.As(err, &launchErr) && !launchErr.Result.Quiescent {
			// A failed launch with uncertain process shutdown must not be
			// replaced merely because no live handle was returned.
			process := &serviceProcess{done: make(chan struct{}), result: launchErr.Result, err: err}
			close(process.done)
			return nil, process, fmt.Errorf("start OpenCode service: %w", err)
		}
		if errors.As(err, &launchErr) && launchErr.OwnershipPersisted {
			s.closeInstance(attempt.instanceID, launchErr.Result)
		}
		return nil, nil, fmt.Errorf("start OpenCode service: %w", err)
	}
	process := &serviceProcess{handle: handle, done: make(chan struct{})}
	endpoint := make(chan string, 1)
	var output sync.WaitGroup
	output.Add(2)
	go func() {
		defer output.Done()
		defer handle.Stdout().Close()
		scanner := bufio.NewScanner(handle.Stdout())
		scanner.Buffer(make([]byte, 4096), 64<<10)
		for scanner.Scan() {
			if address, ok := serviceEndpoint(scanner.Text()); ok {
				select {
				case endpoint <- address:
				default:
				}
			}
		}
		// Keep draining even if a diagnostic exceeded the scanner bound.
		_, _ = io.Copy(io.Discard, handle.Stdout())
	}()
	var diagnostics boundedBuffer
	go func() {
		defer output.Done()
		defer handle.Stderr().Close()
		_, _ = io.Copy(&diagnostics, handle.Stderr())
	}()
	go func() {
		process.result, process.err = handle.Wait(context.Background())
		output.Wait()
		s.closeInstance(attempt.instanceID, process.result)
		close(process.done)
	}()
	var address string
	select {
	case <-ctx.Done():
		return nil, process, fmt.Errorf("wait for OpenCode service address: %w", ctx.Err())
	case <-process.done:
		// The output can name provider configuration, so it is logged and never
		// returned to callers that show errors to the operator.
		slog.Warn("OpenCode service exited before readiness", "output", diagnostics.String())
		return nil, process, fmt.Errorf("OpenCode service exited before readiness; Kingdom requires OpenCode V2 (opencode --version must report 2.x)")
	case address = <-endpoint:
	}
	client, err := NewClient(address, password)
	if err != nil {
		return nil, process, err
	}
	ready := false
	defer func() {
		if !ready {
			client.CloseIdleConnections()
			if attempt.capture != nil {
				attempt.capture.stop()
				attempt.capture = nil
			}
		}
	}()
	if err := client.Health(ctx); err != nil {
		return nil, process, fmt.Errorf("check OpenCode service health: %w", err)
	}
	if err := client.ValidateConfiguration(ctx, s.workDir); err != nil {
		return nil, process, fmt.Errorf("validate OpenCode service configuration: %w", err)
	}
	if err := awaitPlugin(ctx, client, s.workDir); err != nil {
		return nil, process, err
	}
	if attempt.capture, err = startCapture(ctx, client, s.requests.spoolDir); err != nil {
		return nil, process, fmt.Errorf("capture OpenCode service events: %w", err)
	}
	if err := s.requests.recover(ctx); err != nil {
		// Receipts for requests that cannot settle are debt on those requests
		// alone; they must not keep the server from serving others.
		slog.Warn("OpenCode tool receipts remain undelivered", "error", err)
	}
	select {
	case <-process.done:
		return nil, process, fmt.Errorf("OpenCode service exited during readiness")
	default:
	}
	ready = true
	return client, process, nil
}

// Close permanently stops admission, cancels startup and stops the server and
// its gateway, waiting for the guardian's proof for at most the stop budget. A close that
// ran out of budget can be retried; it never permits a replacement server to
// start.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closed = true
	s.cancel()
	attempt := s.attempt
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s.stopBudget)
	defer cancel()
	// The gateway stops accepting calls at once, but a call already open ends
	// only when the server that made it stops, so both stops run together.
	gateway := make(chan error, 1)
	go func() { gateway <- s.requests.close(ctx) }()
	err := errors.Join(stopServer(ctx, attempt), <-gateway)
	s.homeSweep.Wait()
	s.sessionSweep.Wait()
	return err
}

func stopServer(ctx context.Context, attempt *serviceStart) error {
	if attempt == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-attempt.done:
		if attempt.client != nil {
			defer attempt.client.CloseIdleConnections()
		}
		if attempt.capture != nil {
			attempt.capture.stop()
		}
		return stopServiceProcess(ctx, attempt.process)
	}
}

func stopServiceProcess(ctx context.Context, process *serviceProcess) error {
	if process == nil {
		return nil
	}
	select {
	case <-process.done:
		if !process.result.Quiescent {
			return errors.Join(process.err, fmt.Errorf("OpenCode service guardian did not prove process shutdown"))
		}
		return process.err
	default:
	}
	cancelErr := process.handle.Cancel(ctx)
	select {
	case <-ctx.Done():
		return errors.Join(cancelErr, ctx.Err())
	case <-process.done:
		if !process.result.Quiescent {
			return errors.Join(cancelErr, process.err, fmt.Errorf("OpenCode service guardian did not prove process shutdown"))
		}
		return errors.Join(cancelErr, process.err)
	}
}

func serviceEndpoint(line string) (string, bool) {
	var ready struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		return "", false
	}
	address := ready.URL
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	portNumber, portErr := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || portErr != nil || portNumber <= 0 || portNumber > 65535 {
		return "", false
	}
	return address, true
}

// serviceEnvironment gives the trusted server Kingdom's own configuration. It
// keeps the user's OpenCode logins, which live in OpenCode's database, and
// their provider settings, so the server offers the models their OpenCode
// does. It leaves out the rest of the user's configuration, which would start
// their plugins and MCP servers and add their instructions to every prompt,
// and every configuration and Claude file in an agent workspace.
func serviceEnvironment(inherited []string, workDir, runtimeRoot string) ([]string, error) {
	config, err := userProviderConfig(inherited, workDir)
	if err != nil {
		return nil, err
	}
	config["formatter"] = json.RawMessage("false")
	// Kingdom keeps its own snapshots. OpenCode's would copy every new workspace.
	config["snapshots"] = json.RawMessage("false")
	// Search needs a service chosen, or OpenCode asks the user for one, which
	// no one sees. Parallel's free search needs no key or account.
	config["websearch"] = json.RawMessage(`{"provider":"parallel"}`)
	plugins, err := json.Marshal([]string{servicePluginDirectory(runtimeRoot)})
	if err != nil {
		return nil, err
	}
	config["plugins"] = plugins
	encoded, err := encodeConfigJSON(config)
	if err != nil {
		return nil, fmt.Errorf("encode OpenCode service configuration: %w", err)
	}
	env := removeServiceEnv(inherited, "OPENCODE_CONFIG")
	env = replaceServiceEnv(env, "OPENCODE_CONFIG_CONTENT", string(encoded))
	env = replaceServiceEnv(env, "OPENCODE_CONFIG_DIR", serviceConfigDirectory(runtimeRoot))
	// OpenCode would read CLAUDE.md beside files an agent reads, which Kingdom
	// does not check, and the user's ~/.claude instructions and skills.
	env = replaceServiceEnv(env, "OPENCODE_DISABLE_CLAUDE_CODE", "1")
	// OpenCode V2 consults the canonical name before the older alias.
	env = replaceServiceEnv(env, "OPENCODE_CONFIG_PROJECT_DISABLE", "1")
	return replaceServiceEnv(env, "OPENCODE_DISABLE_PROJECT_CONFIG", "1"), nil
}

// servicePluginDirectory holds Kingdom's plugin, and serviceConfigDirectory is
// the server's empty global configuration folder in place of the user's.
func servicePluginDirectory(runtimeRoot string) string { return filepath.Join(runtimeRoot, "plugin") }

func serviceConfigDirectory(runtimeRoot string) string { return filepath.Join(runtimeRoot, "config") }

func removeServiceEnv(env []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(variable string) bool {
		key, _, ok := strings.Cut(variable, "=")
		return ok && serviceEnvNameMatches(key, name)
	})
}

func replaceServiceEnv(env []string, name, value string) []string {
	return append(removeServiceEnv(env, name), name+"="+value)
}

func serviceEnvNameMatches(a, b string) bool {
	return a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b))
}

// captureBrokenWhileIdle reports a server whose event history can no longer
// serve as evidence and that no request is using. Requests that already ended
// unproven stay blocked in canonical state; replacing the server settles
// nothing, it only restores the ability to run new work.
func (s *Service) captureBrokenWhileIdle(attempt *serviceStart) bool {
	return attempt.capture != nil && attempt.capture.healthy() != nil && s.requests.registry.idle()
}

// retireServer stops the server with proof, so a replacement may start.
func (s *Service) retireServer(attempt *serviceStart) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.stopBudget)
	defer cancel()
	attempt.capture.stop()
	if attempt.client != nil {
		attempt.client.CloseIdleConnections()
	}
	return stopServiceProcess(ctx, attempt.process)
}

// boundedBuffer keeps the first bytes written to it, which is where a failed
// start explains itself, and discards the rest.
type boundedBuffer struct {
	mu   sync.Mutex
	data []byte
}

const boundedBufferLimit = 4 << 10

func (b *boundedBuffer) Write(raw []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := boundedBufferLimit - len(b.data); room > 0 {
		b.data = append(b.data, raw[:min(room, len(raw))]...)
	}
	return len(raw), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

// AgentTools is what agents' shell commands get from the host.
type AgentTools struct {
	// Folders are the PATH entries Kingdom started with, in order.
	Folders []shelltools.Folder
	// Extra are the configured toolchain folders, searched first.
	Extra []string
	// Home is the host home folder the PATH was read with.
	Home string
	// Toolchains are the language toolchains found outside PATH.
	Toolchains []shelltools.Toolchain
}

// AgentTools reports the host folders agents' shell commands can use.
func (s *Service) AgentTools() AgentTools {
	sandbox := s.requests.commands.sandbox
	return AgentTools{Folders: sandbox.tools.Folders, Extra: sandbox.toolchains, Home: sandbox.home, Toolchains: sandbox.languages}
}
