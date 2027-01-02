package agenttools

// The page tools let an agent look at pages in a browser Kingdom runs: the
// run's live app, its showcases, and the web its Internet Access allows.
// Kingdom runs them outside the workspace; the app they drive serves a
// read-only copy of it.
const (
	PageOpen     = "page_open"
	PageSnapshot = "page_snapshot"
	// PageRead returns a page's readable text, for reading a long page such
	// as documentation.
	PageRead = "page_read"
	PageClick    = "page_click"
	PageType     = "page_type"
	PagePress    = "page_press"
	PageResize   = "page_resize"
	PageConsole  = "page_console"
	// PageScreenshot shows the agent's model an image of the page, so only
	// a model that accepts images is offered it.
	PageScreenshot = "page_screenshot"
)

var pageTools = []Tool{
	{Name: PageOpen, Runner: Kingdom},
	{Name: PageSnapshot, Runner: Kingdom},
	{Name: PageRead, Runner: Kingdom},
	{Name: PageClick, Runner: Kingdom},
	{Name: PageType, Runner: Kingdom},
	{Name: PagePress, Runner: Kingdom},
	{Name: PageResize, Runner: Kingdom},
	{Name: PageConsole, Runner: Kingdom},
	{Name: PageScreenshot, Runner: Kingdom},
}

// IsPage reports whether name is one of the page tools.
func IsPage(name string) bool {
	for _, tool := range pageTools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
