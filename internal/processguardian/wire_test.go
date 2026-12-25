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
