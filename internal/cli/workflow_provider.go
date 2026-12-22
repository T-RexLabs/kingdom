package cli

import (
	"database/sql"
	"path/filepath"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/providers/provider"
)

// configureWorkflowProvider assembles the shared OpenCode service. The
// install configuration already restricts workflow execution to OpenCode.
func configureWorkflowProvider(cfg installConfig, db *sql.DB, shellPolicy *policyguard.Guard, configPath, credentialPath string) (provider.Managed, string, error) {
	runtimeRoot := opencode.ServiceRuntimeRoot(filepath.Join(cfg.KingdomHome, "runtime"))
	runHomes, err := runHomesRootFunc()
	if err != nil {
		return nil, "", err
	}
	service, err := opencode.NewService(opencode.ServiceConfig{
		BinaryPath:          cfg.Provider.BinaryPath,
		WorkDir:             filepath.Dir(cfg.KingdomHome),
		RuntimeRoot:         runtimeRoot,
		Requests:            providerrequest.NewAuthority(db, nil).WithCommandNetworkPolicy(shellPolicy),
		ShellToolchainRoots: cfg.Provider.Sandbox.ToolchainRoots,
		ShellProtectedPaths: opencode.KingdomShellProtectedPaths(cfg.KingdomHome, cfg.DBPath, configPath, credentialPath),
		RunHomesRoot:        runHomes,
	})
	if err != nil {
		return nil, "", err
	}
	return service, runtimeRoot, nil
}
