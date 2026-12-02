//go:build linux

package processguardian

import "testing"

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
