import type { ReactNode } from "react";
import { builtinAssetURLs, type ThemeAssetURLs } from "@/theme/assets";
import { defaultTheme, type ResolvedThemeManifest } from "@/theme/contract";
import { ThemeContext } from "@/theme/context";
import { ThemeController } from "@/theme/controller";
import type { Time } from "@/theme/time-of-day";

/** The theme context a test renders in: the default theme unless given another, with its bundled assets unless given
 * other asset URLs, pinned to day unless given another time, so a test never depends on the hour it runs at. */
export function TestThemeProvider({ theme = defaultTheme, assetURLs, time = "day", children }: { theme?: ResolvedThemeManifest; assetURLs?: ThemeAssetURLs; time?: Time; children: ReactNode }) {
  const controller = new ThemeController();
  const value = {
    ...controller.getSnapshot(), theme, assetURLs: assetURLs ?? builtinAssetURLs(theme), choice: time, time, chooseTime: () => {},
    refreshCatalog: controller.refreshCatalog, selectTheme: controller.selectTheme,
    previewTheme: controller.previewTheme, cancelPreview: controller.cancelPreview,
  };
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}
