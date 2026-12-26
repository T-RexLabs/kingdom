import { useLayoutEffect, useState } from "react";

export type ElementSize = { width: number; height: number };

/**
 * The content-box size of an element, kept current as it resizes. Zero until
 * it is first laid out; while it is hidden it keeps its last visible size, so
 * what depends on it does not collapse and rebuild when it shows again.
 */
export function useElementSize<T extends HTMLElement>(): [(element: T | null) => void, ElementSize] {
  const [element, setElement] = useState<T | null>(null);
  const [size, setSize] = useState<ElementSize>({ width: 0, height: 0 });
  useLayoutEffect(() => {
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      if (!width && !height) return;
      setSize((previous) =>
        previous.width === width && previous.height === height ? previous : { width, height },
      );
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [element]);
  return [setElement, size];
}
