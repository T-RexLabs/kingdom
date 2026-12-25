//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Extra files reach the command as descriptors 3 and 4 through the gate and
// each native sandbox launcher, and only the command keeps them: the reply
// pipe ends as soon as the still running command closes descriptor 4, and no
// other descriptor is open in it.
func TestRunnerPassesExtraFilesAsDescriptorsThreeAndFour(t *testing.T) {
	const script = `read line <&3 && echo "got $line" >&4 || exit 8
exec 4>&-
fd=5
while [ "$fd" -lt 32 ]; do
	if [ -e "/dev/fd/$fd" ]; then echo "unexpected descriptor $fd" >&2; exit 9; fi
	fd=$((fd + 1))
done
read rest <&3 || true`
	for _, sandboxed := range []bool{false, true} {
		t.Run(map[bool]string{false: "Unsandboxed", true: "Sandboxed"}[sandboxed], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			workspace, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			command := Command{Path: "/bin/sh", Args: []string{"-c", script}, Dir: workspace}
			if sandboxed {
				if err := runner.ProbeSandbox(ctx); err != nil {
					if runtime.GOOS == "darwin" || os.Getenv("KINGDOM_TEST_LINUX_NATIVE_SANDBOX") == "1" {
						t.Fatal(err)
					}
					t.Skipf("native sandbox is unavailable: %v", err)
				}
				scratch, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				command.Sandbox = &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir()}
			}
			commandRead, requests, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			replies, commandWrite, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer closeFiles(requests, replies)
			command.ExtraFiles = []*os.File{commandRead, commandWrite}
			handle, err := runner.Start(ctx, command, func(context.Context, Ownership) error { return nil })
			closeFiles(commandRead, commandWrite)
			if err != nil {
				t.Fatal(err)
			}
			_ = handle.Stdin().Close()
			go func() { _, _ = io.Copy(io.Discard, handle.Stdout()) }()
			stderr := make(chan []byte, 1)
			go func() { output, _ := io.ReadAll(handle.Stderr()); stderr <- output }()
			if _, err := io.WriteString(requests, "ping\n"); err != nil {
				t.Fatal(err)
			}
			// The command waits on descriptor 3 until requests closes, so EOF
			// here proves that no other process holds the reply pipe.
			if err := replies.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			reply, err := io.ReadAll(replies)
			_ = requests.Close() // lets the command finish
			if err != nil || strings.TrimSpace(string(reply)) != "got ping" {
				t.Fatalf("reply %q, error %v, stderr %s", reply, err, <-stderr)
			}
			result, err := handle.Wait(ctx)
			if err != nil || result.ExitCode != 0 || !result.Quiescent {
				t.Fatalf("unexpected result %+v, error %v, stderr %s", result, err, <-stderr)
			}
		})
	}
}

func TestRunnerRefusesTooManyExtraFiles(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	files := make([]*os.File, maxCommandExtraFiles+1)
	for index := range files {
		file, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		files[index] = file
	}
	persisted := false
	_, err = runner.Start(t.Context(), Command{Path: "/bin/true", Dir: t.TempDir(), ExtraFiles: files}, func(context.Context, Ownership) error {
		persisted = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "at most 4") || persisted {
		t.Fatalf("expected a refusal before launch, got %v (ownership persisted %v)", err, persisted)
	}
}
