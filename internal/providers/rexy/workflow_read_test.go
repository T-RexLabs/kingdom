package rexy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/securefs"
)

func TestWorkflowReadRejectsAmbiguousAndProtectedPaths(t *testing.T) {
	for _, raw := range []string{
		`{"path":"ok","path":"other"}`, `{"path":"ok","extra":1}`, `{"Path":"ok"}`,
		`{"path":null}`, `{"path":"../outside"}`, `{"path":"/absolute"}`,
		`{"path":"sub/.KiNgDoM /secret"}`, `{"path":".git/config"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			call := workflowCall{Proposal: workflowProposal{Name: "read", Arguments: json.RawMessage(raw)}}
			if _, err := parseWorkflowRead(call); err == nil {
				t.Fatal("accepted invalid read arguments")
			}
		})
	}
}

func TestWorkflowReadBoundsUTF8Output(t *testing.T) {
	dir := t.TempDir()
	prefix := strings.Repeat("a", workflowReadLimit-1)
	if err := os.WriteFile(filepath.Join(dir, "text"), []byte(prefix+"é"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := securefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	text, truncated, err := readWorkflowText(t.Context(), root, workflowReadInput{Path: "text"})
	if err != nil || !truncated || text != prefix {
		t.Fatalf("length = %d, truncated = %t, error = %v", len(text), truncated, err)
	}
}

func TestWorkflowReadDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("not for the model"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	root, err := securefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if text, _, err := readWorkflowText(t.Context(), root, workflowReadInput{Path: "link"}); err == nil || text != "" {
		t.Fatalf("read followed symlink: text = %q, error = %v", text, err)
	}
}
