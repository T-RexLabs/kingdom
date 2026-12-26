package processguardian

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSandboxSpecValidatesPathAndHiddenFolders(t *testing.T) {
	workspace := t.TempDir()
	tools := filepath.Join(t.TempDir(), "tools")
	for _, test := range []struct {
		name   string
		spec   SandboxSpec
		reject string
	}{
		{name: "folders in roots pass", spec: SandboxSpec{ToolchainRoots: []string{tools}, Path: []string{filepath.Join(tools, "bin")}, HiddenPaths: []string{filepath.Join(tools, "var")}}},
		{name: "relative PATH folder", spec: SandboxSpec{Path: []string{"bin"}}, reject: "absolute and clean"},
		{name: "PATH folder with a list separator", spec: SandboxSpec{Path: []string{filepath.Join(tools, "a"+string(filepath.ListSeparator)+"bin")}}, reject: "list separator"},
		{name: "hidden folder outside every root", spec: SandboxSpec{ToolchainRoots: []string{tools}, HiddenPaths: []string{filepath.Join(filepath.Dir(tools), "var")}}, reject: "inside a toolchain root"},
		{name: "hidden folder equal to its root", spec: SandboxSpec{ToolchainRoots: []string{tools}, HiddenPaths: []string{tools}}, reject: "inside a toolchain root"},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := test.spec
			spec.Workspace, spec.ScratchDir, spec.HomeDir = workspace, t.TempDir(), t.TempDir()
			err := validateSandboxSpec(Command{Path: "/bin/sh", Dir: workspace, Sandbox: &spec})
			if test.reject == "" && err != nil || test.reject != "" && (err == nil || !strings.Contains(err.Error(), test.reject)) {
				t.Fatalf("error %v, want %q", err, test.reject)
			}
		})
	}
}
