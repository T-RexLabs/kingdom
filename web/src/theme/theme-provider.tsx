import { useEffect, useLayoutEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { ThemeContext } from "./context";
import { ThemeController, type ThemeClient } from "./controller";
import { applyPresentation, applyTimeOfDay } from "./presentation";
import { startSplashes } from "@/ludicrous/splash";
import { TimeOfDayClock } from "./time-of-day";
import { fadeTimeChange } from "./time-fade";

export function ThemeProvider({ children, client }: { children: ReactNode; client?: ThemeClient }) {
  const [controller] = useState(() => new ThemeController(client));
  const [clock] = useState(() => new TimeOfDayClock(fadeTimeChange));
  const state = useSyncExternalStore(controller.subscribe, controller.getSnapshot);
  const timeOfDay = useSyncExternalStore(clock.subscribe, clock.getSnapshot);
  const { theme, assetURLs, activePackage } = state;
  const { time } = timeOfDay;
  useLayoutEffect(() => applyPresentation({ theme, assetURLs, activePackage }), [theme, assetURLs, activePackage]);
  useLayoutEffect(() => applyTimeOfDay({ theme, assetURLs, time }), [theme, assetURLs, time]);
  useEffect(() => { void controller.initialize(); return controller.dispose; }, [controller]);
  // Ludicrous's splash on main actions: one listener, which checks each action's own scope.
  useEffect(() => startSplashes(), []);
  return (
    <ThemeContext value={{ ...state, ...timeOfDay, chooseTime: clock.choose, refreshCatalog: controller.refreshCatalog, selectTheme: controller.selectTheme, previewTheme: controller.previewTheme, cancelPreview: controller.cancelPreview }}>
      {state.loading ? <div className="theme-loading" role="status" aria-live="polite"><span className="theme-loading-mark" aria-hidden="true" /><span>Loading your workspace…</span></div> : children}
    </ThemeContext>
  );
}
