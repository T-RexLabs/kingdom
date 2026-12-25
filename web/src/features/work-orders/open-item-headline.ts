/**
 * The first line of an Open Item as plain text, for a one-line mention of it.
 * Items are Markdown and often open with a bolded name, so list, heading and
 * quote markers and inline emphasis are dropped.
 */
export function openItemHeadline(text: string): string {
  const line = text.split("\n").map((value) => value.trim()).find(Boolean) ?? "";
  const plain = line
    .replace(/^(?:[-*+]|\d+[.)]|#{1,6}|>)\s+/, "")
    .replace(/(\*\*|__|\*|_|`)/g, "")
    .trim();
  return plain || "Open Item";
}
