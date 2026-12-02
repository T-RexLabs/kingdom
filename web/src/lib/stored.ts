// Browser storage that may not be there: a private window or blocked site data throws on access. What can't be read
// reads as nothing, and what can't be written is quietly forgotten, so whatever keeps it works the same without it.
type Store = () => Storage;

export function readStored(store: Store, key: string): string | null {
  try {
    return store().getItem(key);
  } catch {
    return null;
  }
}

export function writeStored(store: Store, key: string, value: string) {
  try {
    store().setItem(key, value);
  } catch {
    // Forgotten: see above.
  }
}
