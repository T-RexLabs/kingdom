package browserruntime

import (
	"context"
	"fmt"

	"github.com/chromedp/chromedp"
)

// readableTextScript returns the page's main content as a person sees it,
// laid out by the browser, then the links in it. The main content is the
// page's main landmark or article, or its body without navigation, headers,
// footers and asides.
const readableTextScript = `(() => {
  const main = document.querySelector('main, [role="main"], article');
  const root = main || document.body;
  if (!root) return "";
  const skip = main ? [] : [...root.querySelectorAll('nav, header, footer, aside, [role="navigation"], [role="banner"], [role="contentinfo"]')];
  const saved = skip.map((element) => [element, element.style.display]);
  skip.forEach((element) => { element.style.display = "none"; });
  const text = root.innerText.replace(/\n{3,}/g, "\n\n").trim();
  saved.forEach(([element, display]) => { element.style.display = display; });
  const links = [];
  const seen = new Set();
  for (const a of root.querySelectorAll("a[href]")) {
    const label = a.innerText.trim().replace(/\s+/g, " ");
    if (!label || !/^https?:/.test(a.href) || seen.has(a.href) || skip.some((element) => element.contains(a))) continue;
    seen.add(a.href);
    links.push(label + ": " + a.href);
    if (links.length === 200) break;
  }
  return links.length ? text + "\n\nLinks:\n" + links.join("\n") : text;
})()`

// ReadableText returns the page's main content as a person reads it, then
// its links.
func (t *Tab) ReadableText(ctx context.Context) (string, error) {
	text, err := run(t, ctx, chromedp.Evaluate[string](readableTextScript))
	if err != nil {
		return "", fmt.Errorf("read the page's text: %w", err)
	}
	return text, nil
}
