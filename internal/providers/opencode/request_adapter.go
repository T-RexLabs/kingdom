package opencode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/netaccess"
	"kingdom/internal/processguardian"
)

// Prepared is the provider identity of a request that has been set up but not
// dispatched. Kingdom persists it with the canonical invocation before Execute
// is allowed to send any work.
type Prepared struct {
	ProviderSessionID string
	Identity          providerexecution.RequestIdentity
}

// request tracks one prepared request from Prepare to the end of Execute.
type request struct {
	invocationID string
	attemptID    string
	started      *serviceStart
	directory    string
	profile      profile
	// scratch is the temporary directory that the request's commands share,
	// and home the home directory that every request of its run shares. The
	// request holds both for its profile until it ends.
	scratch  string
	home     string
	identity providerexecution.RequestIdentity
	reused   bool
	model    ModelRef

	mu        sync.Mutex
	executing bool
	stopped   bool
	stop      chan struct{}
	done      chan struct{}
}

// requestRegistry finds requests by the invocation that prepared them and by
// the attempt that a cancellation names.
type requestRegistry struct {
	mu           sync.Mutex
	byInvocation map[string]*request
	byAttempt    map[string]*request
}

func newRequestRegistry() *requestRegistry {
	return &requestRegistry{byInvocation: map[string]*request{}, byAttempt: map[string]*request{}}
}

func (r *requestRegistry) add(req *request) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byInvocation[req.invocationID]; exists {
		return fmt.Errorf("provider invocation %s is already prepared", req.invocationID)
	}
	if _, exists := r.byAttempt[req.attemptID]; exists {
		return fmt.Errorf("provider attempt %s already has a request in progress", req.attemptID)
	}
	r.byInvocation[req.invocationID], r.byAttempt[req.attemptID] = req, req
	return nil
}

func (r *requestRegistry) remove(req *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byInvocation, req.invocationID)
	delete(r.byAttempt, req.attemptID)
}

func (r *requestRegistry) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byInvocation) == 0
}

func (r *requestRegistry) invocation(id string) *request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byInvocation[id]
}

func (r *requestRegistry) attempt(id string) *request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byAttempt[id]
}

// requestStop asks the request's Execute to stop once. It reports whether a
// stop was already pending.
func (r *request) requestStop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return true
	}
	r.stopped = true
	close(r.stop)
	return false
}

// Prepare sets up the request's immutable profile and session without sending
// any work. The returned identity is what the canonical invocation binds.
func (s *Service) Prepare(ctx context.Context, req ExecuteRequest) (Prepared, error) {
	if err := requirePrepareRequest(req); err != nil {
		return Prepared{}, err
	}
	actions := agenttools.Permissions(req.Agent)
	// The request's run or planner chat decides its network: under Off it is
	// offered no search, and its commands get no proxy.
	level, err := s.requests.authority.InternetAccess(ctx, req.AttemptID)
	if err != nil {
		return Prepared{}, err
	}
	if level != netaccess.Off {
		actions = append(actions, agenttools.WebSearch)
	}
	if slices.Contains(actions, "shell") {
		if s.probeShell == nil {
			return Prepared{}, &providerrequest.SandboxPreflightError{
				OperatorMessage: "The native shell sandbox is unavailable. Run this step on a supported host.",
				Cause:           errors.New("required shell sandbox probe is unavailable"),
			}
		}
		proxy := level != netaccess.Off
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = s.probeShell(probeCtx, proxy)
		probeContextErr := probeCtx.Err()
		cancel()
		if err != nil {
			return Prepared{}, &providerrequest.SandboxPreflightError{
				OperatorMessage: sandboxPreflightMessage(runtime.GOOS, proxy, errors.Join(err, probeContextErr)),
				Cause:           err,
			}
		}
	}
	started, err := s.ready(ctx)
	if err != nil {
		return Prepared{}, err
	}
	if err := started.capture.healthy(); err != nil {
		return Prepared{}, err
	}
	directory, err := filepath.EvalSymlinks(filepath.Clean(req.WorkspacePath))
	if err != nil {
		return Prepared{}, fmt.Errorf("resolve OpenCode workspace: %w", err)
	}
	providerID, modelID, ok := strings.Cut(req.Model, "/")
	if !ok || providerID == "" || modelID == "" {
		return Prepared{}, fmt.Errorf("model must name a provider and a model")
	}
	model := ModelRef{ProviderID: providerID, ID: modelID, Variant: req.Variant}
	// A screenshot shows the model an image, so only a model that accepts
	// images is offered one, and the planner a run's stored ones; every
	// other page and run tool works for every model. When OpenCode can't
	// say, the agent goes without screenshots rather than without its step.
	// A model's capabilities are the same in every folder, since workspace
	// configuration is disabled, so they are read at the service's own folder,
	// where Kingdom lists models and which OpenCode has loaded; a folder it has
	// only just met, such as a review's private copy, may list none yet.
	if slices.Contains(actions, "page") {
		images, err := started.client.AcceptsImages(ctx, s.workDir, model)
		if err != nil {
			slog.Warn("offering no screenshots: the model's capabilities are unknown", "model", req.Model, "error", err)
		}
		if images {
			actions = append(actions, "screenshot")
			if slices.Contains(actions, "runs") {
				actions = append(actions, "run_screenshot")
			}
		}
	}
	if req.ResumeFrom != nil {
		if err := s.verifyResumeCheckpoint(ctx, req); err != nil {
			return Prepared{}, err
		}
	}
	p, err := newProfile(req.System, actions)
	if err != nil {
		return Prepared{}, err
	}
	// Each location loads its own plugin instance, so a location the server has
	// not served before must finish loading before its profile can be registered.
	if err := awaitPlugin(ctx, started.client, directory); err != nil {
		return Prepared{}, err
	}
	// A location can carry its own configuration, and a formatter that is on
	// there would change files outside Kingdom's tool admission.
	if err := started.client.ValidateConfiguration(ctx, directory); err != nil {
		return Prepared{}, err
	}
	prepared := &request{
		invocationID: req.InvocationID, attemptID: req.AttemptID, started: started, directory: directory, profile: p, model: model,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	if slices.Contains(actions, "shell") {
		if prepared.home, err = processguardian.HoldRunHome(s.guardianRoot, s.runHomes, req.RunID, p.id, s.requests.commands.sandbox.seedRunHome); err != nil {
			return Prepared{}, errors.Join(err, s.releaseScratch(prepared))
		}
		if prepared.scratch, err = processguardian.CreateShellScratch(s.guardianRoot, p.id); err != nil {
			return Prepared{}, errors.Join(err, s.releaseScratch(prepared))
		}
		prepared.profile.environment = shellEnvironment(prepared.scratch)
	}
	generation, err := registerProfile(ctx, started.client, directory, started.instanceID, prepared.profile)
	if err != nil {
		return Prepared{}, errors.Join(err, s.releaseScratch(prepared))
	}
	sessionID, reused, err := s.prepareSession(ctx, started, req, prepared)
	if err == nil {
		prepared.identity = providerexecution.RequestIdentity{InstanceID: started.instanceID, Generation: generation, Location: directory, SessionID: sessionID, ProfileID: p.id, RequestID: p.requestID}
		prepared.reused = reused
		err = s.requests.registry.add(prepared)
	}
	if err != nil {
		// The client bounds the call; the caller's cancellation must not skip it.
		return Prepared{}, errors.Join(err, retireProfile(context.WithoutCancel(ctx), started.client, directory, p.id), s.releaseScratch(prepared))
	}
	return Prepared{ProviderSessionID: sessionID, Identity: prepared.identity}, nil
}

func requirePrepareRequest(req ExecuteRequest) error {
	switch {
	case strings.TrimSpace(req.InvocationID) == "" || strings.TrimSpace(req.AttemptID) == "":
		return fmt.Errorf("invocation and attempt identity are required")
	case !filepath.IsAbs(req.WorkspacePath):
		return fmt.Errorf("workspace path must be absolute")
	case strings.TrimSpace(req.System) == "" || strings.TrimSpace(req.Agent) == "":
		return fmt.Errorf("agent and system instruction are required")
	case slices.Contains(agenttools.Permissions(req.Agent), "shell") && strings.TrimSpace(req.RunID) == "":
		return fmt.Errorf("a shell request must belong to a run")
	case req.ResumeFrom != nil && (req.ProviderSessionID != "" || req.ForceNewSession || req.OpenContinuationPrompt == nil):
		return fmt.Errorf("explicit resume requires a continuation prompt without another session selection")
	}
	return nil
}

// prepareSession continues the requested session when this server has kept its
// history since creation, and otherwise creates a fresh one.
func (s *Service) prepareSession(ctx context.Context, started *serviceStart, req ExecuteRequest, prepared *request) (string, bool, error) {
	client, directory := started.client, prepared.directory
	if req.ResumeFrom != nil {
		return s.resumeSession(ctx, started, *req.ResumeFrom, prepared)
	}
	if sessionID := req.ProviderSessionID; sessionID != "" && !req.ForceNewSession && started.capture.tracked(sessionID) {
		info, err := client.Session(ctx, directory, sessionID)
		if err != nil {
			return "", false, err
		}
		if filepath.Clean(info.Location.Directory) != directory {
			return "", false, fmt.Errorf("provider session belongs to a different workspace")
		}
		if err := requireEmptyInbox(ctx, client, directory, sessionID); err != nil {
			return "", false, err
		}
		if err := client.SwitchAgent(ctx, directory, sessionID, prepared.profile.id); err != nil {
			return "", false, err
		}
		if info.Model != prepared.model {
			if err := client.SwitchModel(ctx, directory, sessionID, prepared.model); err != nil {
				return "", false, err
			}
		}
		return sessionID, true, nil
	}
	sessionID, err := randomID("ses_")
	if err != nil {
		return "", false, err
	}
	// Tracking precedes creation so the session's origin event is retained.
	if err := started.capture.track(sessionID); err != nil {
		return "", false, err
	}
	spec := SessionSpec{ID: sessionID, Title: "Kingdom " + req.Agent, Agent: prepared.profile.id, Model: prepared.model}
	err = client.CreateSession(ctx, directory, spec)
	if err == nil {
		err = requireEmptyInbox(ctx, client, directory, sessionID)
	}
	if err != nil {
		started.capture.release(sessionID)
		return "", false, err
	}
	return sessionID, false, nil
}

func requireEmptyInbox(ctx context.Context, client *Client, directory, sessionID string) error {
	pending, err := client.PendingInbox(ctx, directory, sessionID)
	if err != nil {
		return err
	}
	if pending != 0 {
		return fmt.Errorf("provider session has undelivered input")
	}
	return nil
}

// Discard releases a prepared request that will not be executed.
func (s *Service) Discard(ctx context.Context, invocationID string) error {
	prepared := s.requests.registry.invocation(invocationID)
	if prepared == nil {
		return nil
	}
	prepared.mu.Lock()
	executing := prepared.executing
	prepared.mu.Unlock()
	if executing {
		return fmt.Errorf("provider invocation %s is executing and must be cancelled", invocationID)
	}
	s.requests.registry.remove(prepared)
	return errors.Join(retireProfile(ctx, prepared.started.client, prepared.directory, prepared.profile.id), s.releaseScratch(prepared))
}

// releaseScratch ends the request's holds on its scratch and run home. A
// command that is not yet proven stopped keeps them until recovery proves it.
func (s *Service) releaseScratch(prepared *request) error {
	if prepared.scratch == "" && prepared.home == "" {
		return nil
	}
	return processguardian.ReleaseShellScratch(context.Background(), s.guardianRoot, prepared.profile.id)
}

// Cancel stops the attempt's request and waits for its Execute to settle the
// evidence. It interrupts only that request's session.
func (s *Service) Cancel(ctx context.Context, attemptID string) error {
	prepared := s.requests.registry.attempt(attemptID)
	if prepared == nil {
		return &AttemptNotFoundError{AttemptID: attemptID}
	}
	prepared.requestStop()
	prepared.mu.Lock()
	executing := prepared.executing
	prepared.mu.Unlock()
	if !executing {
		return nil
	}
	select {
	case <-prepared.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
