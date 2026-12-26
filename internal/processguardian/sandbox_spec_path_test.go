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
		{name: "toolchain variables pass", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + filepath.Join(tools, "jdk"), "UV_PYTHON_INSTALL_DIR=" + tools, "UV_PYTHON_DOWNLOADS=never"}}},
		{name: "other variable", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"LD_PRELOAD=" + filepath.Join(tools, "lib.so")}}, reject: "not allowed"},
		{name: "variable set twice", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + tools, "JAVA_HOME=" + tools}}, reject: "not allowed"},
		{name: "toolchain folder outside every root", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + filepath.Dir(tools)}}, reject: "in a toolchain root"},
		{name: "downloads enabled", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"UV_PYTHON_DOWNLOADS=automatic"}}, reject: "unsupported value"},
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
