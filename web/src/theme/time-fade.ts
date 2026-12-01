import { flushSync } from "react-dom";

let latest: ViewTransition | undefined;

/** Commits a change of the time of day (TimeOfDayClock calls it only when the time itself changes), fading the whole
 * page to it the way the homepage fades its paper: every token, the paper tile, the art and the brand at once. A fade
 * isn't motion, so it runs at every ornament level and with reduced motion too. A hidden tab, or a browser without
 * view transitions, changes at once. Inside the transition the commit is flushed through React, so the old picture is
 * the old time and the new one the new. motion.css times the fade while the root carries `data-time-fade`. */
export function fadeTimeChange(commit: () => void) {
  if (document.visibilityState !== "visible" || typeof document.startViewTransition !== "function") {
    commit();
    return;
  }
  const root = document.documentElement;
  root.setAttribute("data-time-fade", "");
  const fade = document.startViewTransition(() => flushSync(commit));
  latest = fade;
  // A newer fade replaces this one, and only the last to end clears the mark. A fade that was skipped or failed
  // still ends here; the change itself has been committed either way.
  const end = () => { if (latest === fade) root.removeAttribute("data-time-fade"); };
  fade.finished.then(end, end);
}
