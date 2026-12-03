//go:build linux

package processguardian

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxProcessStartTicksIgnoresCommandName(t *testing.T) {
	stat := "123 (a) S 9 (b) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 42 0"
	if ticks, err := linuxProcessStartTicks([]byte(stat)); err != nil || ticks != 42 {
		t.Fatalf("start ticks = %d, error %v", ticks, err)
	}
	for _, invalid := range []string{"", "123 (a) S 1", "123 (a) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 0 0"} {
		if ticks, err := linuxProcessStartTicks([]byte(invalid)); err == nil {
			t.Fatalf("invalid stat %q returned start ticks %d", invalid, ticks)
		}
	}
}

func TestLinuxLegacyProcessIdentityComparison(t *testing.T) {
	marker := strings.Repeat("a", 32)
	current := "boot:42"
	for _, suffix := range []string{":instance:" + marker, ":fd:" + marker, ":instance:" + marker + ":fd:" + marker} {
		t.Run(suffix, func(t *testing.T) {
			if matches, err := processIdentityTokensMatch(current, current+suffix); matches || err == nil {
				t.Fatalf("legacy identity must remain uncertain: matches=%t, err=%v", matches, err)
			}
			if matches, err := processIdentityTokensMatch(current, "boot:41"+suffix); matches || err != nil {
				t.Fatalf("different generation: matches=%t, err=%v", matches, err)
			}
		})
	}
	if matches, err := processIdentityTokensMatch(current, current); !matches || err != nil {
		t.Fatalf("current generation: matches=%t, err=%v", matches, err)
	}
}

func TestLinuxLegacyOwnershipRemainsUnprovedForLiveProcess(t *testing.T) {
	pid := os.Getpid()
	current, err := ProcessIdentityToken(pid)
	if err != nil {
		t.Fatal(err)
	}
	legacy := current + ":instance:" + strings.Repeat("a", 32)
	if matches, err := ProcessIdentityMatches(pid, legacy); matches || err == nil {
		t.Fatalf("legacy process identity: matches=%t, err=%v", matches, err)
	}
	ownership := Ownership{ChildPID: pid, TreeID: pid, ChildIdentityToken: legacy, TreeIdentityToken: legacy}
	if absent, err := acknowledgedTreeAbsent(ownership); absent || err == nil {
		t.Fatalf("legacy ownership: absent=%t, err=%v", absent, err)
	}
	if ManagedProcessAbsent(pid, pid, legacy, legacy) {
		t.Fatal("live process was reported absent using a legacy identity")
	}
}
