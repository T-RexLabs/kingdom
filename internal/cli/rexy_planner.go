package cli

import (
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/planning"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
)

type rexyPlannerConfig struct {
	BinaryPath string `yaml:"binary_path"`
	Model      string `yaml:"model"`
}

func (c rexyPlannerConfig) normalized() (rexyPlannerConfig, error) {
	return c.normalizedFor("rexy_planner")
}

func (c rexyPlannerConfig) normalizedFor(section string) (rexyPlannerConfig, error) {
	c.BinaryPath = strings.TrimSpace(c.BinaryPath)
	if !filepath.IsAbs(c.BinaryPath) {
		return rexyPlannerConfig{}, fmt.Errorf("config %s.binary_path must be absolute", section)
	}
	c.Model = strings.TrimSpace(c.Model)
	if c.Model == "" {
		return rexyPlannerConfig{}, fmt.Errorf("config %s.model is required", section)
	}
	return c, nil
}

func configureRexyPlanner(cfg *rexyPlannerConfig, db *sql.DB) (planning.Agent, string, error) {
	if cfg == nil {
		return nil, "", nil
	}
	binary, err := exec.LookPath(cfg.BinaryPath)
	if err != nil {
		return nil, "", fmt.Errorf("config rexy_planner.binary_path: %w", err)
	}
	if strings.TrimSpace(os.Getenv("HARNESS_OPENAI_API_KEY")) == "" {
		return nil, "", fmt.Errorf("Rexy planning requires HARNESS_OPENAI_API_KEY")
	}
	agent := planning.NewRexyAgent(binary, cfg.Model, providerrequest.NewAuthority(db, nil))
	return agent, cfg.Model, nil
}

func configureRexyAdvisor(cfg *rexyPlannerConfig, db *sql.DB) (provider.Provider, string, error) {
	if cfg == nil {
		return nil, "", nil
	}
	binary, err := exec.LookPath(cfg.BinaryPath)
	if err != nil {
		return nil, "", fmt.Errorf("config rexy_architecture_advisor.binary_path: %w", err)
	}
	if strings.TrimSpace(os.Getenv("HARNESS_OPENAI_API_KEY")) == "" {
		return nil, "", fmt.Errorf("Rexy architecture advisor requires HARNESS_OPENAI_API_KEY")
	}
	authority := providerrequest.NewAuthority(db, nil)
	return rexy.NewArchitectureAdvisor(binary, cfg.Model, authority), cfg.Model, nil
}
