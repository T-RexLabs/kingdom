import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { builtinAssetURLs } from "@/theme/assets";
import { builtInThemes, type ResolvedThemeManifest } from "@/theme/contract";
import { ThemeContext } from "@/theme/context";
import { ThemeController } from "@/theme/controller";
import { EmptyState } from "./empty-state";

const nautilus = builtInThemes.find((theme) => theme.id === "nautilus")!;

function renderWith(theme: ResolvedThemeManifest) {
  const controller = new ThemeController();
  const appearance = {
    ...controller.getSnapshot(), theme, assetURLs: builtinAssetURLs(theme),
    refreshCatalog: controller.refreshCatalog, selectTheme: controller.selectTheme,
    previewTheme: controller.previewTheme, cancelPreview: controller.cancelPreview,
  };
  return render(
    <ThemeContext.Provider value={appearance}>
      <EmptyState title="No Runs Yet" icon={<span data-testid="fallback-icon" />} action={<button type="button">Start</button>}>
        Create a mission to start your first run.
      </EmptyState>
    </ThemeContext.Provider>,
  );
}

it("shows the theme's empty picture above the heading, text, and next step", () => {
  const view = renderWith(nautilus);
  const picture = view.container.querySelector("img");
  expect(picture).toHaveAttribute("alt", "");
  expect(screen.queryByTestId("fallback-icon")).toBeNull();
  expect(picture!.compareDocumentPosition(screen.getByRole("heading", { level: 2, name: "No Runs Yet" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByText("Create a mission to start your first run.")).toBeVisible();
  expect(screen.getByRole("button", { name: "Start" })).toBeEnabled();
});

it("shows the fallback icon when the theme has no empty picture or is minimal", () => {
  for (const theme of [builtInThemes.find((item) => item.id === "software-lab")!, { ...nautilus, surfaces: { ...nautilus.surfaces, ornamentation: "minimal" as const } }]) {
    const view = renderWith(theme);
    expect(view.container.querySelector("img")).toBeNull();
    expect(screen.getByTestId("fallback-icon")).toBeInTheDocument();
    view.unmount();
  }
});
