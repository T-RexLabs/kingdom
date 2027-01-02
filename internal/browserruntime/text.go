package browserruntime

import (
	"context"
	"fmt"

	"github.com/chromedp/chromedp"
)

// readableTextScript returns the page's main content as a person sees it,
// laid out by the browser, then the links in it. The main content is the
// page's main landmark, its one article, or else its body without the page's
// own navigation, banner, footer and asides; a section's header stays. The
// page is never changed.
const readableTextScript = `(() => {
  const articles = document.querySelectorAll("article");
  const main = document.querySelector('main, [role="main"]') || (articles.length === 1 ? articles[0] : null);
  const root = main || document.body;
  if (!root) return "";
  const pagePart = 'body > nav, body > header, body > footer, body > aside, [role="navigation"], [role="banner"], [role="contentinfo"], [role="complementary"]';
  const skip = main ? [] : [...root.querySelectorAll(pagePart)];
  // The page's own parts are taken out of the text read, so the page is
  // never changed.
  let text = root.innerText;
  for (const element of skip) {
    const part = element.innerText.trim();
    if (part) text = text.replace(part, "");
  }
  text = text.replace(/\n{3,}/g, "\n\n").trim();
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
