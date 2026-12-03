import { fireEvent, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { PageTitle } from "@/components/page-title";
import { builtinAssetURLs } from "./assets";
import { builtInThemes, type ResolvedThemeManifest } from "./contract";
import { TestThemeProvider } from "@/test/theme-provider";
import { applyPresentation } from "./presentation";
import { SectionDivider, ThemeScene } from "./primitives";

const nautilus = builtInThemes.find((theme) => theme.id === "nautilus")!;
const lab = builtInThemes.find((theme) => theme.id === "software-lab")!;
const minimal = { ...nautilus, surfaces: { ...nautilus.surfaces, ornamentation: "minimal" as const } };

function renderWith(theme: ResolvedThemeManifest, ui: ReactNode) {
  return render(<TestThemeProvider theme={theme}>{ui}</TestThemeProvider>);
}

describe("page titles", () => {
  it("lays the theme's wash of each page's own shape behind its eyebrow", () => {
    const urls = builtinAssetURLs(nautilus);
    for (const [shape, asset] of [["splash", "art-wash-splash"], ["cloud", "art-wash-cloud"], ["streak", "art-wash-streak"], ["stroke", "art-wash-stroke"]] as const) {
      const view = renderWith(nautilus, <PageTitle eyebrow="Your Workspace" title="Overview" wash={shape} />);
      const wash = view.container.querySelector(`.ui-title-wash[data-wash="${shape}"] img`);
      expect(wash).toHaveAttribute("src", urls[asset]);
      expect(view.getByText("Your Workspace")).toHaveClass("ui-eyebrow");
      expect(view.getByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
      view.unmount();
    }
  });
  it("keeps the eyebrow but paints no wash when the theme has none or is minimal", () => {
    for (const theme of [lab, minimal]) {
      const view = renderWith(theme, <PageTitle eyebrow="Your Workspace" title="Overview" wash="splash" />);
      expect(view.container.querySelector(".ui-title-wash")).toBeNull();
      expect(view.getByText("Your Workspace")).toBeInTheDocument();
      view.unmount();
    }
  });
});

describe("pictures arriving", () => {
  it("waits for a picture to load, then marks it arrived so High fades it in", () => {
    const view = renderWith(nautilus, <PageTitle eyebrow="Your Workspace" title="Overview" wash="splash" />);
    const picture = view.container.querySelector(".ui-title-wash img")!;
    expect(picture).toHaveAttribute("data-arrival", "waiting");
    fireEvent.load(picture);
    expect(picture).toHaveAttribute("data-arrival", "arrived");
  });
  it("shows a picture the browser already holds at once", () => {
    const complete = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, "complete")!;
    const width = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, "naturalWidth")!;
    Object.defineProperty(HTMLImageElement.prototype, "complete", { configurable: true, get: () => true });
    Object.defineProperty(HTMLImageElement.prototype, "naturalWidth", { configurable: true, get: () => 64 });
    try {
      const view = renderWith(nautilus, <PageTitle eyebrow="Your Workspace" title="Overview" wash="splash" />);
      const picture = view.container.querySelector(".ui-title-wash img")!;
      expect(picture).toHaveAttribute("data-arrival", "ready");
      fireEvent.load(picture);
      expect(picture).toHaveAttribute("data-arrival", "ready");
    } finally {
      Object.defineProperty(HTMLImageElement.prototype, "complete", complete);
      Object.defineProperty(HTMLImageElement.prototype, "naturalWidth", width);
    }
  });
});

describe("section dividers", () => {
  it("draws the theme's divider, or a plain rule without one", () => {
    const wave = renderWith(nautilus, <SectionDivider />);
    expect(wave.container.querySelector(".ui-section-divider span")?.getAttribute("style")).toContain(builtinAssetURLs(nautilus)["art-divider"]);
    wave.unmount();
    const plain = renderWith(lab, <SectionDivider />);
    expect(plain.container.querySelector("hr.ui-section-rule")).not.toBeNull();
  });
});

describe("scenes", () => {
  // A theme whose planning picture is its empty-state art, so the scene has a real bundled image.
  const withScene = { ...nautilus, artwork: { ...nautilus.artwork, planningEmpty: "asset:art-empty" } };
  it("writes the words inside the whole picture, and shows only the words without one", () => {
    const scene = renderWith(withScene, <ThemeScene slot="planningEmpty"><h2>Start with an Idea</h2></ThemeScene>);
    expect(scene.container.querySelector(".theme-scene .theme-scene-picture")).toHaveAttribute("src", builtinAssetURLs(nautilus)["art-empty"]);
    expect(scene.container.querySelector(".theme-scene-words h2")).toHaveTextContent("Start with an Idea");
    scene.unmount();
    for (const theme of [nautilus, { ...withScene, surfaces: { ...withScene.surfaces, ornamentation: "minimal" as const } }]) {
      const words = renderWith(theme, <ThemeScene slot="planningEmpty"><h2>Start with an Idea</h2></ThemeScene>);
      expect(words.container.querySelector("img")).toBeNull();
      expect(words.getByRole("heading", { name: "Start with an Idea" })).toBeInTheDocument();
      words.unmount();
    }
  });
});

describe("button shape", () => {
  it("sets every theme's button corners: square, the theme's radius, or a pill", () => {
    const root = document.createElement("div");
    const restore = applyPresentation({ theme: nautilus, assetURLs: builtinAssetURLs(nautilus), activePackage: null }, root);
    expect(root.style.getPropertyValue("--theme-button-radius")).toBe("999px");
    restore();
    expect(root.style.getPropertyValue("--theme-button-radius")).toBe("");
    applyPresentation({ theme: lab, assetURLs: builtinAssetURLs(lab), activePackage: null }, root);
    expect(root.style.getPropertyValue("--theme-button-radius")).toBe("var(--theme-radius)");
    const square = { ...lab, surfaces: { ...lab.surfaces, buttonShape: "square" as const } };
    applyPresentation({ theme: square, assetURLs: builtinAssetURLs(square), activePackage: null }, root);
    expect(root.style.getPropertyValue("--theme-button-radius")).toBe("0px");
  });
});
