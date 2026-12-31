package browserruntime

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// ConsoleKind says what went wrong on a page.
type ConsoleKind string

const (
	// ConsoleError is a console.error call or an error of the browser's
	// log, such as a failed load.
	ConsoleError ConsoleKind = "error"
	// ConsoleException is an exception or a promise rejection nothing caught.
	ConsoleException ConsoleKind = "exception"
	// ConsoleDialog is a JavaScript dialog the tab dismissed.
	ConsoleDialog ConsoleKind = "dialog"
)

// ConsoleEntry is one thing that went wrong on a page.
type ConsoleEntry struct {
	Kind ConsoleKind
	Text string
}

// A tab keeps the newest maxConsoleEntries entries, each cut at
// maxConsoleText bytes, so a noisy page cannot grow Kingdom's memory.
const (
	maxConsoleEntries = 100
	maxConsoleText    = 2 << 10
)

// ConsoleErrors returns the entries logged since the last call, oldest
// first, and how many older ones were dropped to stay within the limit.
func (t *Tab) ConsoleErrors() ([]ConsoleEntry, int) { return t.console.take() }

// watch records the tab's console errors and exceptions, and dismisses
// every JavaScript dialog so that none blocks the page. Both end with the
// tab.
func (t *Tab) watch() {
	messages := chromedp.Console(t.ctx)
	dialogs := chromedp.Events(t.ctx, page.JavascriptDialogOpening)
	target := chromedp.FromContext(t.ctx).Target
	go func() {
		for message, err := range messages {
			if err != nil {
				return
			}
			switch message.Type {
			case chromedp.ConsoleError:
				t.console.add(ConsoleError, describe(message))
			case chromedp.ConsoleException:
				t.console.add(ConsoleException, message.Text)
			}
		}
	}()
	go func() {
		for dialog, err := range dialogs {
			if err != nil {
				return
			}
			t.console.add(ConsoleDialog, string(dialog.Type)+": "+dialog.Message)
			// The page waits for the answer, so it does not wait for the
			// tab's lock, which the action that opened the dialog holds.
			_, _ = cdp.Call(t.ctx, target, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: false})
		}
	}()
}

type consoleLog struct {
	mu      sync.Mutex
	entries []ConsoleEntry
	dropped int
}

func (c *consoleLog) add(kind ConsoleKind, text string) {
	if len(text) > maxConsoleText {
		cut := maxConsoleText
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = strings.ToValidUTF8(text[:cut], "") + "…"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, ConsoleEntry{Kind: kind, Text: text})
	if extra := len(c.entries) - maxConsoleEntries; extra > 0 {
		c.entries = c.entries[extra:]
		c.dropped += extra
	}
}

func (c *consoleLog) take() ([]ConsoleEntry, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, dropped := c.entries, c.dropped
	c.entries, c.dropped = nil, 0
	return entries, dropped
}

// describe is a console error's text, with the address of a load that
// failed: the browser's own text names only the error, such as
// net::ERR_TUNNEL_CONNECTION_FAILED.
func describe(message chromedp.ConsoleMessage) string {
	if message.Source != "network" || message.URL == "" || strings.Contains(message.Text, message.URL) {
		return message.Text
	}
	return message.Text + " (" + message.URL + ")"
}
