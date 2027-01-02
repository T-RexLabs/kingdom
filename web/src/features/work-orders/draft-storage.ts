import { useSyncExternalStore } from "react";

// Whether this browser can save work order drafts. Storage can be full or
// blocked, which is a fact about the browser rather than form state, so the
// form reads it like any other external store.
let saveFailed = false;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getSnapshot() {
  return saveFailed;
}

export function saveDraft(key: string, draft: unknown) {
  let failed = false;
  try {
    sessionStorage.setItem(key, JSON.stringify(draft));
  } catch {
    failed = true;
  }
  if (failed === saveFailed) return;
  saveFailed = failed;
  listeners.forEach((listener) => listener());
}

export function useDraftSaveFailed() {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
