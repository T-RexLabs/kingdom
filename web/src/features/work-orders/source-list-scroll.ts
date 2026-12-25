/** Marks the element that scrolls a session's source rows. */
export const SOURCE_LIST_ATTRIBUTE = "data-source-list";

/**
 * Scrolls the source list, and only the list, just enough to show the whole
 * element, or its top when it is taller than the list. Rows are laid out
 * against the list, so their offsets are positions inside it.
 */
export function revealInSourceList(element: Element | null | undefined) {
  if (!(element instanceof HTMLElement)) return;
  const list = element.closest<HTMLElement>(`[${SOURCE_LIST_ATTRIBUTE}]`);
  if (!list) return;
  const top = element.offsetTop;
  const bottom = top + element.offsetHeight;
  if (top < list.scrollTop) list.scrollTop = top;
  else if (bottom > list.scrollTop + list.clientHeight) list.scrollTop = Math.min(top, bottom - list.clientHeight);
}
