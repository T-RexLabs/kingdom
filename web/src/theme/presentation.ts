import { ornamentSetProperties } from "./ornament-sets";
import { defaultTheme } from "./contract";
import { artworkURL, builtinAssetURLs, cssURL, imageAssetURL, themeFonts } from "./assets";
import { applyBrowserBrand } from "./browser-brand";
import { preparePaperTiles, readyPaperTile } from "./paper";
import type { ThemeState } from "./controller";
import { readTimeChoice, timeOf, type Time } from "./time-of-day";

export function tokenVariable(slot: string): string {
  return `--theme-${slot.replaceAll(".", "-").replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)}`;
}

/** Sets style properties and attributes on a root, returning what puts them back as they were. */
function setOn(root: HTMLElement, properties: Record<string, string>, attributes: Record<string, string | null>): () => void {
  const previous = Object.fromEntries(Object.keys(properties).map((key) => [key, [root.style.getPropertyValue(key), root.style.getPropertyPriority(key)]]));
  const oldAttributes = Object.fromEntries(Object.keys(attributes).map((key) => [key, root.getAttribute(key)]));
  for (const [key, value] of Object.entries(properties)) root.style.setProperty(key, value);
  for (const [key, value] of Object.entries(attributes)) {
    if (value === null) root.removeAttribute(key);
    else root.setAttribute(key, value);
  }
  return () => {
    for (const [key, [value, priority]] of Object.entries(previous)) {
      if (value) root.style.setProperty(key, value, priority);
      else root.style.removeProperty(key);
    }
    for (const [key, value] of Object.entries(oldAttributes)) {
      if (value === null) root.removeAttribute(key);
      else root.setAttribute(key, value);
    }
  };
}

// Only a schema-validated manifest reaches these functions. Token values are
// hex colors; all other CSS values below come from fixed application rules.

/** The theme's presentation apart from its colors: type, surfaces, chrome, and the browser's tab icon. Its colors
 * come from applyTimeOfDay, which changes through the day without reloading any of this. */
export function applyPresentation(state: Pick<ThemeState, "theme" | "assetURLs" | "activePackage">, root: HTMLElement = document.documentElement): () => void {
  const { theme, assetURLs, activePackage } = state;
  const fonts = themeFonts(theme, assetURLs, activePackage?.resolvedDigest ?? "builtin");
  const restore = setOn(root, {
    "--theme-font-body": fonts.families.body,
    "--theme-font-display": fonts.families.display,
    "--theme-font-mono": fonts.families.mono,
    "--theme-weight-body": String(theme.typography.bodyWeight),
    "--theme-weight-heading": String(theme.typography.headingWeight),
    "--theme-radius": `${theme.surfaces.radius}px`,
    "--theme-border-width": `${theme.surfaces.borderWidth}px`,
    "--theme-shadow": theme.surfaces.elevation === "soft" ? "0 12px 40px rgb(0 0 0 / 0.12)" : "none",
    // A zero shadow can be composed with classic inset bevels; `none` cannot.
    "--theme-surface-shadow": theme.surfaces.elevation === "soft" ? "0 12px 40px rgb(0 0 0 / 0.12)" : "0 0 transparent",
    "--theme-button-radius": buttonRadius[theme.surfaces.buttonShape ?? "rounded"],
    ...ornamentSetProperties(theme.surfaces.ornamentSet, theme.surfaces.radius, theme.surfaces.borderWidth),
  }, {
    "data-theme": theme.id,
    "data-ornamentation": theme.surfaces.ornamentation,
    "data-ornament-set": theme.surfaces.ornamentSet,
    "data-chrome": theme.surfaces.chrome ?? "flat",
    "data-paper": artworkURL(theme, assetURLs, theme.artwork.paper) ? "" : null,
  });
  // The tab icon keeps the theme's day colors, so it stays the same through the day.
  const day = theme.times.day.tokens;
  const restoreBrowserBrand = root === document.documentElement ? applyBrowserBrand(imageAssetURL(theme, assetURLs, theme.icons.brand), day.canvas, day["accent.base"]) : undefined;
  const loaded: FontFace[] = [];
  let disposed = false;
  if (typeof FontFace !== "undefined" && document.fonts) {
    for (const { family, url } of fonts.loads) {
      const font = new FontFace(family, `url("${url}")`, { display: "swap", weight: "1 1000" });
      void font.load().then((face) => {
        if (!disposed) { document.fonts.add(face); loaded.push(face); }
      }).catch(() => { /* The fixed fallback stack remains readable. */ });
    }
  }
  return () => {
    disposed = true;
    restoreBrowserBrand?.();
    for (const font of loaded) document.fonts.delete(font);
    restore();
  };
}

/** One time of day's colors: its tokens, the scheme of browser-drawn controls, the browser's toolbar color, and the
 * paper drawn as faintly as that time needs. Cheap, so the time can change without reloading the theme. */
export function applyTimeOfDay(state: Pick<ThemeState, "theme" | "assetURLs"> & { time: Time }, root: HTMLElement = document.documentElement): () => void {
  const { theme, assetURLs, time } = state;
  const colors = theme.times[time];
  const paper = artworkURL(theme, assetURLs, theme.artwork.paper);
  // Paper tiles are drawn at half their pixel size, so the grain stays sharp on dense screens.
  const paperValue = (tile: string | undefined) => tile ? `image-set(${cssURL(tile)} 2x)` : "none";
  const restore = setOn(root, {
    ...Object.fromEntries(Object.entries(colors.tokens).map(([slot, value]) => [tokenVariable(slot), value])),
    "--theme-art-paper": paperValue(paper && readyPaperTile(paper, time)),
    "color-scheme": colors.colorScheme,
  }, { "data-time": time });
  let disposed = false;
  if (paper) preparePaperTiles(paper, time, (tile) => { if (!disposed) root.style.setProperty("--theme-art-paper", paperValue(tile)); });
  const chromeColor = root === document.documentElement ? document.querySelector<HTMLMetaElement>('meta[name="theme-color"]') : null;
  const previousChromeColor = chromeColor?.content;
  if (chromeColor) chromeColor.content = colors.tokens.canvas;
  return () => {
    disposed = true;
    if (chromeColor && previousChromeColor !== undefined) chromeColor.content = previousChromeColor;
    restore();
  };
}

// Every theme root sets its own button corners, so a nested preview never inherits its page's shape.
const buttonRadius = { square: "0px", rounded: "var(--theme-radius)", pill: "999px" } as const;

// Call once before mounting authentication/loading surfaces, at the person's time of
// day. The actual pinned revision remains behind ThemeProvider's workspace-aware
// loading boundary.
export function initializeDefaultPresentation(): () => void {
  const state = { theme: defaultTheme, assetURLs: builtinAssetURLs(defaultTheme), activePackage: null, time: timeOf(readTimeChoice()) };
  const restoreTheme = applyPresentation(state);
  const restoreTime = applyTimeOfDay(state);
  return () => { restoreTime(); restoreTheme(); };
}
