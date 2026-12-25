package browserruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"

	"kingdom/internal/processguardian"
)

const (
	// startTimeout bounds the browser's first answer on the pipe.
	startTimeout = 30 * time.Second
	// maxOutput is how much of the browser's output a failed start reports.
	maxOutput = 16 << 10
)

// guardedProcess is a chromedp.Allocator that starts the browser through the
// process guardian. It starts one browser; done closes once the guardian has
// proven that all of its processes stopped, or once it is clear none will
// start.
type guardedProcess struct {
	runner  *processguardian.Runner
	persist processguardian.PersistOwnership
	command processguardian.Command
	output  tailBuffer

	mu      sync.Mutex
	started bool
	done    chan struct{}
	// result and err are set before done closes.
	result processguardian.Result
	err    error
}

// Allocate starts the browser. Canceling ctx closes its pipe, which makes
// the browser exit; one that has not exited after closeGrace is stopped by
// the guardian.
func (p *guardedProcess) Allocate(ctx context.Context, opts ...chromedp.BrowserOption) (*chromedp.Browser, error) {
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return nil, errors.New("a browser process starts one browser")
	}
	p.started = true
	p.mu.Unlock()

	// The browser reads commands from descriptor 3 and writes to 4.
	browserIn, commands, err := os.Pipe()
	if err != nil {
		p.finish(processguardian.Result{}, err)
		return nil, err
	}
	replies, browserOut, err := os.Pipe()
	if err != nil {
		closeAll(browserIn, commands)
		p.finish(processguardian.Result{}, err)
		return nil, err
	}
	command := p.command
	command.ExtraFiles = []*os.File{browserIn, browserOut}
	handle, err := p.runner.Start(ctx, command, p.persist)
	// The guardian passed the browser's ends on; no copy stays here.
	closeAll(browserIn, browserOut)
	if err != nil {
		closeAll(commands, replies)
		var launch *processguardian.LaunchError
		result := processguardian.Result{}
		if errors.As(err, &launch) {
			result = launch.Result
		}
		p.finish(result, err)
		return nil, fmt.Errorf("start the browser process: %w", err)
	}
	_ = handle.Stdin().Close()
	var drained sync.WaitGroup
	for _, stream := range []io.Reader{handle.Stdout(), handle.Stderr()} {
		drained.Go(func() { _, _ = io.Copy(&p.output, stream) })
	}
	conn := chromedp.NewPipeConn(replies, commands)
	exited := make(chan struct{})
	go func() {
		result, err := handle.Wait(context.Background())
		drained.Wait()
		_ = conn.Close()
		close(exited)
		p.finish(result, err)
	}()
	go func() {
		select {
		case <-ctx.Done():
		case <-exited:
			return
		}
		_ = conn.Close()
		select {
		case <-exited:
		case <-time.After(closeGrace):
			_ = handle.Cancel(context.Background())
		}
	}()
	browser, err := chromedp.NewBrowserTransport(ctx, conn, opts...)
	if err == nil {
		startCtx, cancel := context.WithTimeout(ctx, startTimeout)
		_, err = cdp.Call(startCtx, browser, cdpbrowser.GetVersion, cdp.Empty{})
		cancel()
	}
	if err != nil {
		_ = handle.Cancel(context.Background())
		<-p.done
		return nil, fmt.Errorf("the browser did not answer: %w\n%s", err, p.output.String())
	}
	return browser, nil
}

// Wait blocks until the browser's processes are proven stopped.
func (p *guardedProcess) Wait() { <-p.done }

// Attaches tells chromedp that the guardian, not chromedp, owns the browser
// process: chromedp's contexts then neither close the browser nor wait for
// its process. Browser.Stop does both, and the guardian proves the stop.
func (p *guardedProcess) Attaches() bool { return true }

// abandon closes done when no browser was started, so nothing waits for a
// process that never ran.
func (p *guardedProcess) abandon() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		p.started = true
		p.err = ErrStopped
		close(p.done)
	}
}

func (p *guardedProcess) finish(result processguardian.Result, err error) {
	p.result, p.err = result, err
	close(p.done)
}

// tailBuffer keeps the last maxOutput bytes of the browser's output.
type tailBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if extra := len(b.data) - maxOutput; extra > 0 {
		b.data = b.data[extra:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

func closeAll(files ...*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}
