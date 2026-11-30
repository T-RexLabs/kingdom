import { createContext, useContext } from "react";
import type { ThemeController, ThemeState } from "./controller";
import type { TimeChoice, TimeOfDay } from "./time-of-day";
import type { CopySlot } from "./contract";
import { roleIdentity } from "./contract";

export type ThemeContextValue = ThemeState & Pick<ThemeController, "refreshCatalog" | "selectTheme" | "previewTheme" | "cancelPreview"> & TimeOfDay & { chooseTime: (choice: TimeChoice) => void };
export const ThemeContext = createContext<ThemeContextValue | null>(null);
export function useTheme() {
  const context = useContext(ThemeContext);
  if (!context) throw new Error("useTheme must be used within ThemeProvider");
  return context;
}
export function useThemeCopy(slot: CopySlot): string { return useTheme().theme.copy[slot]; }
export function useRoleIdentity(role: string) { return roleIdentity(useTheme().theme, role); }
