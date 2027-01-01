package processguardian

import (
	"strings"
	"testing"
)

func TestValidateWireSpecBoundsExtraFiles(t *testing.T) {
	valid := wireSpec{
		Version: "v1", GuardID: strings.Repeat("a", 32), Capability: strings.Repeat("b", 64),
		CancelGraceMS: 1, CancelForceMS: 1, Command: Command{Path: "/bin/true"},
	}
	for _, count := range []int{0, maxCommandExtraFiles} {
		spec := valid
		spec.ExtraFiles = count
		if err := validateWireSpec(spec); err != nil {
			t.Errorf("%d extra files: %v", count, err)
		}
	}
	for _, count := range []int{-1, maxCommandExtraFiles + 1} {
		spec := valid
		spec.ExtraFiles = count
		if err := validateWireSpec(spec); err == nil || !strings.Contains(err.Error(), "extra files") {
			t.Errorf("%d extra files: got %v, want a refusal", count, err)
		}
	}
}

func TestValidateSandboxSpecChecksLoopbackPorts(t *testing.T) {
	workspace, scratch := t.TempDir(), t.TempDir()
	sandbox := func(ports ...int) Command {
		spec := &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ProxyURL: "http://user:secret@127.0.0.1:42371"}
		for _, port := range ports {
			spec.LoopbackPorts = append(spec.LoopbackPorts, LoopbackPort{Port: port})
		}
		return Command{Path: "/bin/true", Dir: workspace, Sandbox: spec}
	}
	if err := validateSandboxSpec(sandbox(41001, 41002)); err != nil {
		t.Fatal(err)
	}
	for name, command := range map[string]Command{
		"zero":         sandbox(0),
		"privileged":   sandbox(80),
		"too many":     sandbox(41001, 41002, 41003, 41004, 41005, 41006, 41007, 41008, 41009),
		"out of range": sandbox(65536),
		"duplicate":    sandbox(41001, 41001),
		"broker port":  sandbox(42371),
	} {
		if err := validateSandboxSpec(command); err == nil || !strings.Contains(err.Error(), "loopback port") {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
}

func TestValidateSandboxSpecChecksHostPorts(t *testing.T) {
	workspace, scratch := t.TempDir(), t.TempDir()
	sandbox := func(ports ...int) Command {
		spec := &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ProxyURL: "http://user:secret@127.0.0.1:42371", LoopbackPorts: []LoopbackPort{{Port: 41001}}}
		spec.HostPorts = ports
		return Command{Path: "/bin/true", Dir: workspace, Sandbox: spec}
	}
	if err := validateSandboxSpec(sandbox(3000, 5432)); err != nil {
		t.Fatal(err)
	}
	many := make([]int, maxHostPorts+1)
	for i := range many {
		many[i] = 3000 + i
	}
	for name, command := range map[string]Command{
		"zero":          sandbox(0),
		"privileged":    sandbox(80),
		"out of range":  sandbox(65536),
		"duplicate":     sandbox(3000, 3000),
		"broker port":   sandbox(42371),
		"loopback port": sandbox(41001),
		"too many":      sandbox(many...),
	} {
		if err := validateSandboxSpec(command); err == nil || !strings.Contains(err.Error(), "host port") {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
}

func TestValidateSandboxSpecChecksWritableNames(t *testing.T) {
	workspace := t.TempDir()
	command := func(readOnly bool, names ...string) Command {
		return Command{Path: "/bin/true", Dir: workspace, Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(),
			ReadOnlyWorkspace: readOnly, WritableNames: names,
		}}
	}
	for name, valid := range map[string]Command{
		"read-only":            command(true),
		"read-only with names": command(true, "node_modules", ".next"),
	} {
		if err := validateSandboxSpec(valid); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, invalid := range map[string]Command{
		"names on a writable workspace": command(false, "node_modules"),
		"empty":                         command(true, ""),
		"dot":                           command(true, "."),
		"parent":                        command(true, ".."),
		"nested":                        command(true, "web/node_modules"),
		"backslash":                     command(true, `web\node_modules`),
		"duplicate":                     command(true, ".next", ".next"),
	} {
		if err := validateSandboxSpec(invalid); err == nil || !strings.Contains(err.Error(), "writable name") {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
}

func TestValidateSandboxSpecChecksVariables(t *testing.T) {
	workspace := t.TempDir()
	command := func(variables ...string) Command {
		return Command{Path: "/bin/true", Dir: workspace, Sandbox: &SandboxSpec{
			Workspace: workspace, ScratchDir: t.TempDir(), HomeDir: t.TempDir(), Variables: variables,
		}}
	}
	if err := validateSandboxSpec(command("PORT=4173", "EMPTY=", "_UNDERSCORE1=x")); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]Command{
		"no value":  command("PORT"),
		"no name":   command("=4173"),
		"bad name":  command("BAD-NAME=x"),
		"digit":     command("1PORT=x"),
		"nul":       command("PORT=41\x0073"),
		"duplicate": command("PORT=1", "PORT=2"),
	} {
		if err := validateSandboxSpec(invalid); err == nil || !strings.Contains(err.Error(), "variable") {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
}
