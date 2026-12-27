package preview

import (
	"bytes"
	_ "embed"
	"io"
	"strconv"
	"strings"
)

// bridgePath is where a preview's front serves the bridge script, on the
// app's own origin, so a page whose policy allows only its own scripts still
// runs it. The app cannot use the path itself.
const bridgePath = "/__kingdom/preview-bridge.js"

// bridgeTag loads the bridge without holding up the page.
const bridgeTag = `<script src="` + bridgePath + `" async></script>`

// bridgeScanLimit is how far into a page the bridge looks for its place.
const bridgeScanLimit = 64 << 10

const bridgeOriginPlaceholder = "__KINGDOM_UI_ORIGIN__"

//go:embed bridge.js
var bridgeSource string

// bridgeScript is the bridge for a preview framed by Kingdom's UI at
// uiOrigin, the only page it reports to and takes requests from.
func bridgeScript(uiOrigin string) string {
	return strings.Replace(bridgeSource, bridgeOriginPlaceholder, strconv.Quote(uiOrigin), 1)
}

// withBridge adds the bridge tag to an HTML page as it streams: after the
// opening head tag, or after the html tag when the body comes first. Only
// the page's first bytes are held, until that place is found; a page with
// neither tag there passes through unchanged.
func withBridge(body io.ReadCloser) io.ReadCloser {
	return &bridgeInjector{body: body}
}

type bridgeInjector struct {
	body    io.ReadCloser
	held    []byte
	pending []byte
	decided bool
	err     error
}

func (r *bridgeInjector) Read(p []byte) (int, error) {
	for !r.decided {
		chunk := make([]byte, 16<<10)
		n, err := r.body.Read(chunk)
		r.held = append(r.held, chunk[:n]...)
		at, known := bridgePlace(r.held, err != nil)
		switch {
		case known && at >= 0:
			r.pending = append(append(append(make([]byte, 0, len(r.held)+len(bridgeTag)), r.held[:at]...), bridgeTag...), r.held[at:]...)
			r.decided = true
		case known, err != nil, len(r.held) >= bridgeScanLimit:
			r.pending, r.decided = r.held, true
		}
		if err != nil {
			r.err = err
		}
	}
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.err != nil {
		return 0, r.err
	}
	return r.body.Read(p)
}

func (r *bridgeInjector) Close() error { return r.body.Close() }

// bridgePlace finds where the bridge tag goes in a page's first bytes: just
// after the opening head tag, or after the html tag if the body starts
// before any head. known is false while more of the page could still tell;
// at is -1 when the page has no such place.
func bridgePlace(page []byte, complete bool) (at int, known bool) {
	lower := bytes.ToLower(page)
	head := tagStart(lower, "<head")
	body := tagStart(lower, "<body")
	if head >= 0 && (body < 0 || head < body) {
		return tagEnd(lower, head, complete)
	}
	if body < 0 && !complete {
		return -1, false
	}
	if html := tagStart(lower, "<html"); html >= 0 && (body < 0 || html < body) {
		return tagEnd(lower, html, complete)
	}
	return -1, true
}

// tagStart is where the first tag named by open starts, such as "<head" but
// not "<header", or -1. A name at the very end of what arrived is not a tag
// yet: the next byte tells.
func tagStart(lower []byte, open string) int {
	for offset := 0; ; {
		i := bytes.Index(lower[offset:], []byte(open))
		if i < 0 {
			return -1
		}
		next := offset + i + len(open)
		if next < len(lower) {
			if c := lower[next]; c == '>' || c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
				return offset + i
			}
		}
		offset = next
	}
}

// tagEnd is just past the '>' of the tag starting at start.
func tagEnd(lower []byte, start int, complete bool) (int, bool) {
	end := bytes.IndexByte(lower[start:], '>')
	if end < 0 {
		return -1, complete
	}
	return start + end + 1, true
}
