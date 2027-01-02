package bootstrapassets

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/core/providerpolicy"
	"kingdom/internal/dbmigrations"
	"kingdom/policies"
)

func newScaffoldPaths(t *testing.T) (projectRoot string, kingdomHome string) {
	t.Helper()
	projectRoot = t.TempDir()
	kingdomHome = filepath.Join(projectRoot, ".kingdom")
	return projectRoot, kingdomHome
}

func TestWriteScaffoldDoesNotOverwriteWithoutForce(t *testing.T) {
	t.Parallel()

	_, kingdomHome := newScaffoldPaths(t)
	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatalf("initial scaffold write: %v", err)
	}

	policyPath := filepath.Join(kingdomHome, "policies", "retry_policy.yaml")
	if err := os.WriteFile(policyPath, []byte("custom"), 0o644); err != nil {
		t.Fatalf("write override file: %v", err)
	}

	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatalf("second scaffold write: %v", err)
	}

	raw, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read network policy: %v", err)
	}
	if string(raw) != "custom" {
		t.Fatalf("expected existing policy preserved, got %q", string(raw))
	}

	if err := WriteScaffold(kingdomHome, true); err != nil {
		t.Fatalf("forced scaffold write: %v", err)
	}

	raw, err = os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read forced network policy: %v", err)
	}
	if string(raw) == "custom" {
		t.Fatalf("expected force to overwrite policy")
	}
}

func TestScaffoldedProviderPolicyLoads(t *testing.T) {
	t.Parallel()

	_, kingdomHome := newScaffoldPaths(t)
	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatalf("scaffold write: %v", err)
	}

	policyPath := filepath.Join(kingdomHome, "policies", "opencode_provider_policy.yaml")
	if _, err := providerpolicy.LoadPolicyFromFile(policyPath); err != nil {
		t.Fatalf("load scaffolded provider policy: %v", err)
	}
}

func TestWriteScaffoldLeavesOpenCodeConfigurationToOpenCode(t *testing.T) {
	t.Parallel()

	projectRoot, kingdomHome := newScaffoldPaths(t)
	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatalf("scaffold write: %v", err)
	}

	for _, path := range []string{
		filepath.Join(projectRoot, ".opencode"),
		filepath.Join(kingdomHome, "opencode"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected scaffold not to create %s, stat err=%v", path, err)
		}
	}
}

func TestFreshScaffoldContainsCanonicalMigrations(t *testing.T) {
	t.Parallel()
	_, kingdomHome := newScaffoldPaths(t)
	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(kingdomHome, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"0001_initial_schema.up.sql",
		"0002_events_execution_activity_index.up.sql",
		"0003_external_sources_and_idempotency_retention.up.sql",
		"0004_resumable_workspace_tree_cleanup.up.sql",
		"0005_agent_voice_and_guidance.up.sql",
		"0006_planning_session_owned_cascades.up.sql",
		"0007_provider_request_ownership.up.sql",
		"0008_attempt_resume_checkpoints.up.sql",
		"0009_links.up.sql",
		"0010_orphaned_command_closure.up.sql",
		"0011_drop_plan_documents.up.sql",
		"0012_drop_workspaces.up.sql",
		"0013_restart_recovery.up.sql",
		"0014_drop_governance_agent_settings.up.sql",
		"0015_when_rounds_run_out.up.sql",
		"0016_round_decisions.up.sql",
		"0017_planning_session_origins.up.sql",
		"0018_provider_tool_grants.up.sql",
		"0019_provider_session_removals.up.sql",
		"0020_drop_attempt_provider_timeout.up.sql",
		"0021_tool_receipt_started.up.sql",
		"0022_showcases.up.sql",
		"0023_preview_service_instances.up.sql",
		"0024_browser_instances.up.sql",
		"0025_captures.up.sql",
		"0026_planning_run_views.up.sql",
		"0027_allowed_hosts.up.sql",
		"0028_internet_access.up.sql",
		"0029_network_hosts.up.sql",
		"0030_planner_browser.up.sql",
	}
	if len(entries) != len(want) {
		t.Fatalf("fresh scaffold has %d migrations, want %d", len(entries), len(want))
	}
	for i, name := range want {
		if entries[i].Name() != name {
			t.Fatalf("migration %d = %q, want %q", i, entries[i].Name(), name)
		}
		got, err := os.ReadFile(filepath.Join(kingdomHome, "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		canonical, err := dbmigrations.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, canonical) {
			t.Fatalf("scaffold migration %s differs from canonical SQL", name)
		}
	}
}

// kd init can start inside any Go project; the files it writes must come
// from kd itself, never from a policies or contracts folder nearby.
func TestWriteScaffoldIgnoresProjectFilesWithKingdomNames(t *testing.T) {
	projectRoot, kingdomHome := newScaffoldPaths(t)
	for name, content := range map[string]string{
		"go.mod":                          "module example.com/app\n",
		"policies/access.yaml":            "allow: everything\n",
		"contracts/schemas/x.schema.json": "{}\n",
	} {
		path := filepath.Join(projectRoot, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(projectRoot)

	if err := WriteScaffold(kingdomHome, false); err != nil {
		t.Fatalf("scaffold write: %v", err)
	}

	entries, err := os.ReadDir(filepath.Join(kingdomHome, "policies"))
	if err != nil {
		t.Fatalf("read policies: %v", err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		written, err := os.ReadFile(filepath.Join(kingdomHome, "policies", entry.Name()))
		if err != nil {
			t.Fatalf("read written policy: %v", err)
		}
		builtIn, err := fs.ReadFile(policies.Defaults, entry.Name())
		if err != nil {
			t.Fatalf("policy %s is not one of kd's: %v", entry.Name(), err)
		}
		if !bytes.Equal(written, builtIn) {
			t.Fatalf("policy %s differs from kd's built-in copy", entry.Name())
		}
	}
	want := []string{"opencode_provider_policy.yaml", "retry_policy.yaml"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("policies = %v, want %v", names, want)
	}
	if _, err := os.Stat(filepath.Join(kingdomHome, "schemas")); !os.IsNotExist(err) {
		t.Fatalf("schemas folder must not be written, stat err = %v", err)
	}
}
