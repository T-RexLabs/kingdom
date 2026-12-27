// Package guardedshell implements the process boundary for managed shell calls.
package guardedshell

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"kingdom/internal/processguardian"
)

const (
	OutputLimit = 64 << 10
	cancelLimit = 10 * time.Second
)

// command builds the platform shell payload. Callers must supply the mandatory
// sandbox and launch it through a process guardian, not directly.
func command(line, directory string, env []string) processguardian.Command {
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			systemRoot = `C:\Windows`
		}
		return processguardian.Command{Path: filepath.Join(systemRoot, "System32", "cmd.exe"), Args: []string{"/D", "/C", line}, Dir: directory, Env: env}
	}
	return processguardian.Command{Path: "/bin/sh", Args: []string{"-c", line}, Dir: directory, Env: env}
}

// supervise drains bounded output and cancels the command tree when its
// context ends, returning only after the guardian reports a result.
func supervise(ctx context.Context, handle processguardian.Handle) (string, bool, processguardian.Result, error) {
	_ = handle.Stdin().Close()
	finished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancelCtx, cancel := context.WithTimeout(context.Background(), cancelLimit)
			defer cancel()
			_ = handle.Cancel(cancelCtx)
		case <-finished:
		}
	}()
	var stdout, stderr []byte
	var stdoutTruncated, stderrTruncated bool
	var drains sync.WaitGroup
	drains.Add(2)
	drain := func(reader io.ReadCloser, target *[]byte, truncated *bool) {
		defer drains.Done()
		defer reader.Close()
		*target, _ = io.ReadAll(io.LimitReader(reader, OutputLimit))
		discarded, _ := io.Copy(io.Discard, reader)
		*truncated = discarded > 0
	}
	go drain(handle.Stdout(), &stdout, &stdoutTruncated)
	go drain(handle.Stderr(), &stderr, &stderrTruncated)
	result, err := handle.Wait(context.Background())
	close(finished)
	drains.Wait()
	return string(stdout) + string(stderr), stdoutTruncated || stderrTruncated, result, err
}
