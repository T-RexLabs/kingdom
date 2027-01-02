import type { ActivityItem } from "./activity-view";

/** A web page an agent opened with page_open. */
export type PageSource = { id: string; url: string; label: string };

/** A web search an agent made. */
export type SearchSource = { id: string; query: string };

export type ActivitySources = { pages: PageSource[]; searches: SearchSource[] };

/**
 * The web pages the calls opened and the searches they made, in order, once
 * each. A call that failed or hasn't finished found nothing.
 */
export function buildActivitySources(items: ActivityItem[]): ActivitySources {
  const pages: PageSource[] = [];
  const searches: SearchSource[] = [];
  const seen = new Set<string>();
  for (const item of items) {
    if (item.kind !== "tool" || item.toolStatus !== "completed") continue;
    if (item.toolName === "page_open") {
      const address = inputField(item.input, "url")?.trim();
      const url = webAddress(address);
      if (address && url && !seen.has(`page:${url.href}`)) {
        seen.add(`page:${url.href}`);
        pages.push({ id: item.id, url: address, label: pageLabel(url) });
      }
    } else if (item.toolName === "websearch") {
      const query = inputField(item.input, "query")?.trim();
      if (query && !seen.has(`search:${query.toLowerCase()}`)) {
        seen.add(`search:${query.toLowerCase()}`);
        searches.push({ id: item.id, query });
      }
    }
  }
  return { pages, searches };
}

function inputField(input: string | undefined, name: string): string | undefined {
  if (!input) return undefined;
  try {
    const value = (JSON.parse(input) as Record<string, unknown>)[name];
    return typeof value === "string" ? value : undefined;
  } catch {
    return undefined;
  }
}

function webAddress(raw: string | undefined): URL | null {
  if (!raw) return null;
  try {
    const url = new URL(raw);
    return url.protocol === "http:" || url.protocol === "https:" ? url : null;
  } catch {
    return null;
  }
}

/** "sqlite.org/wal.html": the host without "www." and the path. */
function pageLabel(url: URL): string {
  const host = url.hostname.replace(/^www\./, "");
  return url.pathname === "/" ? host : host + url.pathname;
}
