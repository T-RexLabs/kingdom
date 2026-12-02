import type { ReactNode } from "react";
import { builtinAssetURLs, type ThemeAssetURLs } from "@/theme/assets";
import { defaultTheme, type ResolvedThemeManifest } from "@/theme/contract";
import { ThemeContext } from "@/theme/context";
import { ThemeController } from "@/theme/controller";

/** The theme context a test renders in: the default theme unless given another, with its bundled assets unless given
 * other asset URLs. */
export function TestThemeProvider({ theme = defaultTheme, assetURLs, children }: { theme?: ResolvedThemeManifest; assetURLs?: ThemeAssetURLs; children: ReactNode }) {
  const controller = new ThemeController();
  const value = {
    ...controller.getSnapshot(), theme, assetURLs: assetURLs ?? builtinAssetURLs(theme),
    refreshCatalog: controller.refreshCatalog, selectTheme: controller.selectTheme,
    previewTheme: controller.previewTheme, cancelPreview: controller.cancelPreview,
  };
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}
