package main

import (
	"os"
	"testing"
)

func TestEnvOrDefaultAllowEmpty(t *testing.T) {
	const key = "KINGDOM_TEST_ALLOW_EMPTY"
	previous, existed := os.LookupEnv(key)
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, previous)
		} else {
			_ = os.Unsetenv(key)
		}
	})

	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got := envOrDefaultAllowEmpty(key, "official"); got != "official" {
		t.Fatalf("unset value=%q", got)
	}
	if err := os.Setenv(key, ""); err != nil {
		t.Fatal(err)
	}
	if got := envOrDefaultAllowEmpty(key, "official"); got != "" {
		t.Fatalf("explicit blank value=%q", got)
	}
	if err := os.Setenv(key, " override "); err != nil {
		t.Fatal(err)
	}
	if got := envOrDefaultAllowEmpty(key, "official"); got != "override" {
		t.Fatalf("override value=%q", got)
	}
}
