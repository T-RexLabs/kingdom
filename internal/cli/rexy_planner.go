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
)

type rexyPlannerConfig struct {
	BinaryPath string `yaml:"binary_path"`
	Model      string `yaml:"model"`
}

func (c rexyPlannerConfig) normalized() (rexyPlannerConfig, error) {
	c.BinaryPath = strings.TrimSpace(c.BinaryPath)
	if !filepath.IsAbs(c.BinaryPath) {
		return rexyPlannerConfig{}, fmt.Errorf("config rexy_planner.binary_path must be absolute")
	}
	c.Model = strings.TrimSpace(c.Model)
	if c.Model == "" {
		return rexyPlannerConfig{}, fmt.Errorf("config rexy_planner.model is required")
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
