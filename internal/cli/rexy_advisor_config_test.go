package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadRexyAdvisorConsultationScope(t *testing.T) {
	const config = `kingdom_home: /kingdom
db_path: /kingdom/state.db
server:
  listen: 127.0.0.1:8080
  base_path: /kingdom
provider:
  engine: opencode
  governance_mode: autonomous
rexy_architecture_advisor:
  binary_path: " /kingdom/sidecar "
  model: " fixture-model "
`
	for _, scenario := range []struct {
		name, extra string
		wantAll     bool
	}{
		{name: "architecture only"},
		{name: "expanded", extra: "  all_bundled_consultations: true\n", wantAll: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(config+scenario.extra), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := readInstallConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			advisor := cfg.RexyAdvisor
			if advisor == nil || advisor.BinaryPath != "/kingdom/sidecar" || advisor.Model != "fixture-model" || advisor.AllBundledConsultations != scenario.wantAll {
				t.Fatalf("advisor config = %+v, want normalized settings with expanded scope %t", advisor, scenario.wantAll)
			}
		})
	}
}
