package cli

import (
	"os"
	"strings"
	"testing"
)

func TestRexyPlannerConfigIsOptIn(t *testing.T) {
	cfg, err := readInstallConfig(writeInstallConfigForTest(t, testInstallConfigServer, testInstallConfigProvider, ""))
	if err != nil {
		t.Fatal(err)
	}
	agent, model, err := configureRexyPlanner(cfg.RexyPlanner, nil)
	if err != nil || agent != nil || model != "" || cfg.Provider.Engine != "opencode" {
		t.Fatalf("default planner injection = %v, model = %q, engine = %q, err = %v", agent, model, cfg.Provider.Engine, err)
	}
}

func TestRexyPlannerConfigRequiresBinaryAndModel(t *testing.T) {
	for _, scenario := range []struct{ name, fields, want string }{
		{"relative binary", "  binary_path: planner\n  model: fixed\n", "binary_path must be absolute"},
		{"missing model", "  binary_path: /opt/planner\n", "model is required"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			path := writeInstallConfigForTest(t, testInstallConfigServer, testInstallConfigProvider, "rexy_planner:\n"+scenario.fields)
			if _, err := readInstallConfig(path); err == nil || !strings.Contains(err.Error(), scenario.want) {
				t.Fatalf("configuration error = %v, want %q", err, scenario.want)
			}
		})
	}
}

func TestConfigureRexyPlannerRequiresCredentials(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := writeInstallConfigForTest(t, testInstallConfigServer, testInstallConfigProvider, "rexy_planner:\n  binary_path: "+binary+"\n  model: fixed\n")
	cfg, err := readInstallConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARNESS_OPENAI_API_KEY", "")
	if _, _, err := configureRexyPlanner(cfg.RexyPlanner, nil); err == nil || !strings.Contains(err.Error(), "HARNESS_OPENAI_API_KEY") {
		t.Fatalf("missing credentials error = %v", err)
	}
	t.Setenv("HARNESS_OPENAI_API_KEY", "fixture")
	agent, model, err := configureRexyPlanner(cfg.RexyPlanner, nil)
	if err != nil || agent == nil || model != "fixed" || cfg.Provider.Engine != "opencode" {
		t.Fatalf("opt-in planner = %v, model = %q, engine = %q, err = %v", agent, model, cfg.Provider.Engine, err)
	}
}
