//go:build darwin || linux

package processguardian

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kingdom/internal/commandsandbox"
)

// The most extra files a command may have reach it as descriptors 3 to 6
// through the gate and each native sandbox launcher, also behind loopback
// port holds, and only the command keeps them: the reply pipe ends as soon as
// the still running command closes descriptor 4, and no other descriptor is
// open in it.
func TestRunnerPassesExtraFilesToTheCommandOnly(t *testing.T) {
	const script = `read line <&3 && echo "got $line" >&4 || exit 8
exec 4>&-
for fd in 5 6; do [ -e "/dev/fd/$fd" ] || { echo "missing descriptor $fd" >&2; exit 7; }; done
fd=7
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
				// Port holds come before the extra files in the guardian.
				for range 2 {
					listener, hold, err := commandsandbox.ReserveLoopbackPort(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer listener.Close()
					if hold != nil {
						defer hold.Close()
					}
					command.Sandbox.LoopbackPorts = append(command.Sandbox.LoopbackPorts, LoopbackPort{Port: listener.Addr().(*net.TCPAddr).Port, Hold: hold})
				}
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
			filler, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer filler.Close()
			command.ExtraFiles = []*os.File{commandRead, commandWrite, filler, filler}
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

func TestRunnerRefusesInvalidExtraFiles(t *testing.T) {
	runner, err := NewRunner(Config{RuntimeRoot: t.TempDir(), CancelGrace: time.Second, CancelForce: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	tooMany := make([]*os.File, maxCommandExtraFiles+1)
	for index := range tooMany {
		tooMany[index] = file
	}
	for name, tc := range map[string]struct {
		files []*os.File
		want  string
	}{
		"too many": {tooMany, "at most 4"},
		"nil file": {[]*os.File{file, nil}, "extra file 1 is missing"},
	} {
		persisted := false
		_, err = runner.Start(t.Context(), Command{Path: "/bin/sh", Dir: t.TempDir(), ExtraFiles: tc.files}, func(context.Context, Ownership) error {
			persisted = true
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), tc.want) || persisted {
			t.Errorf("%s: expected a refusal before launch naming %q, got %v (ownership persisted %v)", name, tc.want, err, persisted)
		}
	}
}
