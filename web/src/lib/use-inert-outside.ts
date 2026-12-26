import { useEffect } from "react";
import { OVERLAY_ROOT_ID } from "./overlay-system";

/**
 * While active, makes everything on the page except one element inert, the
 * way a modal dialog does, but without moving the element: what it holds,
 * such as a loaded frame, stays as it is. Popovers and notifications keep
 * working, since they live in the overlay root.
 */
export function useInertOutside(element: HTMLElement | null, active: boolean) {
  useEffect(() => {
    if (!element || !active) return;
    const marked: Element[] = [];
    for (let node: HTMLElement | null = element; node && node !== document.body; node = node.parentElement) {
      for (const sibling of node.parentElement?.children ?? []) {
        if (sibling === node || sibling.id === OVERLAY_ROOT_ID || sibling.hasAttribute("inert")) continue;
        sibling.setAttribute("inert", "");
        marked.push(sibling);
      }
    }
    return () => marked.forEach((sibling) => sibling.removeAttribute("inert"));
  }, [element, active]);
}
