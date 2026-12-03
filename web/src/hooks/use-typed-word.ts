import { useEffect, useEffectEvent } from "react";

/** Where typing is someone writing, or working a dialog or a widget that reads keys itself, never a word to the page. */
const writing = "input, textarea, select, [contenteditable], [role='dialog'], [role='menu'], [role='listbox'], [role='combobox'], [role='textbox']";

/**
 * Calls `onTyped` when `word` is typed on the page: its letters in order, in any case, outside a field, a dialog or a
 * menu and with no modifier held, and not mid-composition. Shift and Caps Lock are neither a letter nor a break; any other key starts the word again.
 */
export function useTypedWord(word: string, onTyped: () => void) {
  const typed = useEffectEvent(onTyped);
  useEffect(() => {
    let sofar = "";
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Shift" || e.key === "CapsLock") return;
      const target = e.target instanceof Element ? e.target : null;
      if (e.isComposing || e.metaKey || e.ctrlKey || e.altKey || e.key.length !== 1 || target?.closest(writing)) {
        sofar = "";
        return;
      }
      sofar = (sofar + e.key.toLowerCase()).slice(-word.length);
      if (sofar === word) {
        sofar = "";
        typed();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [word]);
}
