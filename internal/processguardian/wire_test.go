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
