package opencode

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The plugin refuses to start unless Kingdom's tool list is one it can honour,
// so a tool list it misreads can never leave a stock tool running without a
// grant.
func TestPluginStartsOnlyWithAToolListItCanHonour(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	directory := t.TempDir()
	if err := installPlugin(directory); err != nil {
		t.Fatal(err)
	}
	// setup checks its configuration before it touches the server, so a bare
	// context shows whether the configuration was accepted.
	script := `const plugin = (await import(` + "`file://${process.argv[1]}`" + `)).default
try {
  await plugin.setup({ location: { directory: "/project" } })
} catch (error) {
  console.log(error.message)
}`
	for _, tc := range []struct {
		name, tools string
		refused     bool
	}{
		{name: "the registry's list", tools: pluginTools()},
		{name: "missing", tools: "", refused: true},
		{name: "not a list", tools: `{}`, refused: true},
		{name: "empty", tools: `[]`, refused: true},
		{name: "no runner", tools: `[{"name":"write","kind":"opencode"}]`, refused: true},
		{name: "unknown runner", tools: `[{"name":"write","runner":"elsewhere"}]`, refused: true},
		{name: "no name", tools: `[{"runner":"opencode"}]`, refused: true},
		{name: "a Kingdom tool the plugin cannot run", tools: `[{"name":"write","runner":"opencode"},{"name":"webfetch","runner":"kingdom"}]`, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := exec.Command(node, "--input-type=module", "--eval", script, filepath.Join(directory, "index.js"))
			command.Env = append(os.Environ(), "KINGDOM_AUTHORITY_URL=http://127.0.0.1:1", "KINGDOM_AUTHORITY_TOKEN=token", "KINGDOM_INSTANCE_ID=instance", "KINGDOM_OUTBOX_DIR="+t.TempDir())
			if tc.tools != "" {
				command.Env = append(command.Env, "KINGDOM_TOOLS="+tc.tools)
			}
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("node: %v\n%s", err, output)
			}
			if refused := strings.Contains(string(output), "Kingdom runtime configuration is missing or invalid"); refused != tc.refused {
				t.Fatalf("refused=%t, want %t; output:\n%s", refused, tc.refused, output)
			}
		})
	}
}
