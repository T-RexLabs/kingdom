package cli

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/providers/rexy/rexytest"
)

func TestInitComposesRexyWithoutOpenCode(t *testing.T) {
	projectRoot := t.TempDir()
	binary := rexytest.Binary(t)
	const model = "gpt-fixture"
	if err := runInitCommand(io.Discard, []string{
		"--path", projectRoot,
		"--provider-engine", "rexy",
		"--rexy-binary-path", binary,
		"--rexy-model", model,
	}); err != nil {
		t.Fatalf("init Rexy installation: %v", err)
	}

	configPath := filepath.Join(projectRoot, ".kingdom", "config.yaml")
	cfg, err := readInstallConfig(configPath)
	if err != nil {
		t.Fatalf("load Rexy configuration: %v", err)
	}
	if cfg.Provider.Engine != "rexy" || cfg.RexyPlanner == nil || cfg.RexyPlanner.BinaryPath != binary || cfg.RexyPlanner.Model != model {
		t.Fatalf("unexpected provider configuration: %q, %#v", cfg.Provider.Engine, cfg.RexyPlanner)
	}

	cfg.Provider.BinaryPath = filepath.Join(projectRoot, "missing-opencode")
	credentialPath := filepath.Join(cfg.KingdomHome, "credential")
	providers, err := configureWorkflowProvider(cfg, nil, nil, configPath, credentialPath)
	if err != nil {
		t.Fatalf("compose Rexy with unavailable OpenCode: %v", err)
	}
	defer func() {
		if err := providers.close(); err != nil {
			t.Errorf("close workflow providers: %v", err)
		}
	}()
	if providers.openCode != nil || providers.rexy == nil {
		t.Fatalf("unexpected workflow adapters: OpenCode=%T Rexy=%T", providers.openCode, providers.rexy)
	}
	if providers.openCodeRoot == "" || providers.rexyRoot == "" || providers.openCodeRoot == providers.rexyRoot {
		t.Fatalf("expected distinct recovery roots for both engines: OpenCode=%q Rexy=%q", providers.openCodeRoot, providers.rexyRoot)
	}
	models, err := providers.models.List(context.Background(), true)
	if err != nil || len(models) != 1 || models[0].Id != "openai/"+model || models[0].ModelName != model {
		t.Fatalf("expected configured Rexy model %q, got %#v (%v)", model, models, err)
	}
}

func TestInitRequiresExplicitRexyModelAndSidecar(t *testing.T) {
	if err := runInitCommand(io.Discard, []string{"--path", t.TempDir(), "--provider-engine", "rexy"}); err == nil || !strings.Contains(err.Error(), "rexy_planner.binary_path and rexy_planner.model") {
		t.Fatalf("expected missing Rexy configuration error, got %v", err)
	}
}
