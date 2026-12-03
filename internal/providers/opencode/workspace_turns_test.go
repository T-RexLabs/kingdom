package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
)

func fileCall(bound *boundRun, callID string) providerrequest.NativeCall {
	return providerrequest.NativeCall{Identity: bound.identity, MessageID: "msg_assistant", CallID: callID, Tool: "read", Input: []byte(`{"path":"target/a.txt"}`)}
}

// awaitFile waits until a command under test has created its marker.
func awaitFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}

func TestFileToolChecksItsPathAfterARunningCommandHasEnded(t *testing.T) {
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	writeFile(t, "own", bound.workspace, "target", "a.txt")
	outside := realTempDir(t)
	writeFile(t, "private", outside, "a.txt")
	command := make(chan error, 1)
	go func() {
		_, err := bridge.invoke(context.Background(), shellCall(bound, "call-shell", "touch started; sleep 1; rm -r target; ln -s '"+outside+"' target"))
		command <- err
	}()
	awaitFile(t, filepath.Join(bound.workspace, "started"))
	// The path is still the workspace's own file here.
	if grant, err := bridge.admitFileTool(context.Background(), fileCall(bound, "call-read"), []string{"target/a.txt"}); err == nil {
		t.Fatalf("a file tool was admitted through a link the command made: %#v", grant)
	}
	if err := <-command; err != nil {
		t.Fatal(err)
	}
	var grants int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_native_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("a refused file tool received a grant: %d %v", grants, err)
	}
}

func TestCommandWaitsForAdmittedFileTools(t *testing.T) {
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	g := &gateway{authority: bound.authority, commands: bridge}
	writeFile(t, "own", bound.workspace, "target", "a.txt")
	var grants []providerrequest.Grant
	for _, callID := range []string{"call-1", "call-2"} {
		grant, err := bridge.admitFileTool(context.Background(), fileCall(bound, callID), []string{"target/a.txt"})
		if err != nil || !grant.Execute {
			t.Fatalf("file tools must run side by side: %#v %v", grant, err)
		}
		grants = append(grants, grant)
	}
	if replay, err := bridge.admitFileTool(context.Background(), fileCall(bound, "call-1"), []string{"target/a.txt"}); err != nil || replay.Execute {
		t.Fatalf("replay %#v %v", replay, err)
	}
	command := make(chan error, 1)
	go func() {
		_, err := bridge.invoke(context.Background(), shellCall(bound, "call-shell", "touch ran"))
		command <- err
	}()
	finish := func(grant providerrequest.Grant) {
		t.Helper()
		started := true
		raw := mustJSON(t, nativeReceipt{Identity: bound.identity, GrantID: grant.ID, IdentityDigest: grant.Digest, Outcome: "completed", NativeStarted: &started})
		if _, err := g.finish(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
	}
	// A repeated receipt must not end the other tool's turn.
	finish(grants[0])
	finish(grants[0])
	select {
	case err := <-command:
		t.Fatalf("the command did not wait for the second file tool: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	finish(grants[1])
	if err := <-command; err != nil {
		t.Fatal(err)
	}
	awaitFile(t, filepath.Join(bound.workspace, "ran"))
}

func TestWaitingForATurnEndsWithItsCaller(t *testing.T) {
	bound := newBoundRun(t)
	bridge, _ := newTestBridge(t, bound)
	grant, err := bridge.admitFileTool(context.Background(), fileCall(bound, "call-1"), []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := bridge.invoke(ctx, shellCall(bound, "call-shell", "touch ran")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a waiting command must end with its caller: %v", err)
	}
	var claims int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&claims); err != nil || claims != 0 {
		t.Fatalf("a command that never had its turn was claimed: %d %v", claims, err)
	}
	// The abandoned wait must not have taken a turn.
	bridge.finishFileTool(bound.identity, grant.ID)
	if _, err := bridge.invoke(context.Background(), shellCall(bound, "call-shell", "touch ran")); err != nil {
		t.Fatal(err)
	}
}

func TestFileToolsStayClosedAfterACommandThatMayStillRun(t *testing.T) {
	var turns workspaceTurns
	for range 2 {
		if err := turns.take(context.Background(), shellCommands); err != nil {
			t.Fatal(err)
		}
	}
	waiting := make(chan error, 1)
	go func() { waiting <- turns.take(context.Background(), fileTools) }()
	turns.abandon()
	if err := <-waiting; err == nil {
		t.Fatal("a file tool ran beside a command that may still run")
	}
	turns.leave()
	turns.abandon()
	if err := turns.take(context.Background(), fileTools); err == nil {
		t.Fatal("file tools opened again without proof that the command stopped")
	}
}

func TestGatewayRefusesAFileToolOutsideTheWorkspace(t *testing.T) {
	bound := newBoundRun(t)
	g := newTestGateway(t, bound)
	for name, paths := range map[string]any{"outside": []string{"a.txt", "../b.txt"}, "unreported": nil} {
		call := admission(bound, "call-1")
		call["paths"] = paths
		if status, result := g.post(t, "/v1/native/admit", g.token, call); status != http.StatusConflict {
			t.Fatalf("%s paths were admitted: %d %v", name, status, result)
		}
	}
	var grants int
	if err := bound.db.QueryRow(`SELECT count(*) FROM provider_native_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("a refused file tool received a grant: %d %v", grants, err)
	}
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
