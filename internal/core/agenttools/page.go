package agenttools

// The page tools let an agent look at the pages its work forms in a browser
// Kingdom runs: the run's live app and its showcases. Kingdom runs them
// outside the workspace; the app they drive serves a read-only copy of it.
const (
	PageOpen     = "page_open"
	PageSnapshot = "page_snapshot"
	PageClick    = "page_click"
	PageType     = "page_type"
	PagePress    = "page_press"
	PageResize   = "page_resize"
	PageConsole  = "page_console"
)
