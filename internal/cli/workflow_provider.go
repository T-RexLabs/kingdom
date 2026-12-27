package cli

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"kingdom/internal/api"
	"kingdom/internal/core/policyguard"
	"kingdom/internal/execution/guardedshell"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/planning"
	"kingdom/internal/processguardian"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
)

type workflowProviders struct {
	managed      *rexy.ManagedClient
	openCode     provider.Managed
	rexy         provider.Provider
	models       api.ProviderModelCatalog
	openCodeRoot string
	rexyRoot     string
}

func (p workflowProviders) close() error {
	if p.managed != nil {
		return p.managed.Close()
	}
	if p.openCode == nil {
		return nil
	}
	return p.openCode.Close()
}

func configureWorkflowProvider(cfg installConfig, db *sql.DB, shellPolicy *policyguard.Guard, configPath, credentialPath string) (workflowProviders, error) {
	runtimeDir := filepath.Join(cfg.KingdomHome, "runtime")
	providers := workflowProviders{
		openCodeRoot: opencode.ServiceRuntimeRoot(runtimeDir),
		rexyRoot:     filepath.Join(runtimeDir, "rexy-workflow"),
	}
	authority := providerrequest.NewAuthority(db, nil).WithCommandNetworkPolicy(shellPolicy)
	protected := opencode.KingdomShellProtectedPaths(cfg.KingdomHome, cfg.DBPath, configPath, credentialPath)
	switch cfg.Provider.Engine {
	case "rexy":
		if cfg.RexyPlanner == nil {
			return workflowProviders{}, fmt.Errorf("Rexy workflow requires rexy_planner configuration")
		}
		providerID := rexy.WorkflowModelProviderID
		if cfg.RexyPlanner.Provider != "" {
			providerID = cfg.RexyPlanner.Provider
			private, err := os.UserConfigDir()
			if err != nil {
				return workflowProviders{}, err
			}
			state := filepath.Join(private, "kingdom", "managed", fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.KingdomHome+"\x00"+providerID+"\x00"+cfg.RexyPlanner.Account))))
			providers.managed, err = rexy.StartManaged(context.Background(), cfg.RexyPlanner.BinaryPath, state, providerID, cfg.RexyPlanner.Account, cfg.RexyPlanner.Effort)
			if err != nil {
				return workflowProviders{}, err
			}
			if err := providers.managed.RequireModel(context.Background(), cfg.RexyPlanner.Model); err != nil {
				_ = providers.close()
				return workflowProviders{}, err
			}
			protected = append(protected, state)
		}
		executor, err := configureRexyWorkflow(cfg, authority, providers.rexyRoot, protected, providers.managed)
		if err != nil {
			_ = providers.close()
			return workflowProviders{}, err
		}
		providers.rexy = executor
		providers.models = api.NewFixedProviderModelCatalog([]provider.Model{{ID: cfg.RexyPlanner.Model, ProviderID: providerID}})
		return providers, nil
	case "opencode":
	default:
		return workflowProviders{}, fmt.Errorf("unsupported workflow provider engine %q", cfg.Provider.Engine)
	}

	runHomes, err := runHomesRootFunc()
	if err != nil {
		return workflowProviders{}, err
	}
	service, err := opencode.NewService(opencode.ServiceConfig{
		BinaryPath:          cfg.Provider.BinaryPath,
		WorkDir:             filepath.Dir(cfg.KingdomHome),
		RuntimeRoot:         providers.openCodeRoot,
		Requests:            authority,
		ShellToolchainRoots: cfg.Provider.Sandbox.ToolchainRoots,
		ShellProtectedPaths: protected,
		RunHomesRoot:        runHomes,
	})
	if err != nil {
		return workflowProviders{}, err
	}
	providers.openCode = service
	providers.models = api.NewOpenCodeProviderModelCatalog(service, nil, api.ProviderModelCatalogTTL)
	return providers, nil
}

func configureRexyWorkflow(cfg installConfig, authority *providerrequest.Authority, runtimeRoot string, protected []string, client *rexy.ManagedClient) (provider.Provider, error) {
	binary, err := exec.LookPath(cfg.RexyPlanner.BinaryPath)
	if err != nil {
		return nil, fmt.Errorf("config rexy_planner.binary_path: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve trusted Kingdom executable: %w", err)
	}
	trusted := []string{executable, binary}
	sandbox, err := guardedshell.NewSandboxConfig(cfg.Provider.Sandbox.ToolchainRoots, append(protected, trusted...))
	if err != nil {
		return nil, fmt.Errorf("configure required Rexy shell sandbox: %w", err)
	}
	sandbox.RuntimeRoot = runtimeRoot
	for _, path := range trusted {
		canonical, err := guardedshell.ResolveSandboxPath(path)
		if err != nil {
			return nil, fmt.Errorf("resolve trusted service path %q: %w", path, err)
		}
		sandbox.TrustedServicePaths = append(sandbox.TrustedServicePaths, path)
		if canonical != path {
			sandbox.TrustedServicePaths = append(sandbox.TrustedServicePaths, canonical)
		}
	}
	guardian, err := processguardian.NewRunner(processguardian.Config{
		RuntimeRoot: runtimeRoot,
		CancelGrace: time.Second,
		CancelForce: time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize Rexy command guardian: %w", err)
	}
	shell := rexy.WorkflowShell{
		RuntimeRoot: runtimeRoot,
		Runner:      guardedshell.NewRunner(authority, guardian, os.Environ(), sandbox),
	}
	return rexy.NewGuardedWorkflowExecutor(binary, cfg.RexyPlanner.Model, authority, nil, shell).WithManagedClient(client), nil
}

func (p workflowProviders) planner(cfg *rexyPlannerConfig, db *sql.DB) (planning.Agent, string, error) {
	if p.managed == nil {
		return configureRexyPlanner(cfg, db)
	}
	return planning.NewManagedRexyAgent(p.managed, cfg.Model, providerrequest.NewAuthority(db, nil)), cfg.Model, nil
}
