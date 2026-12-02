import { useEffect, useRef } from "react";
import { startSeaStrip, type SeaStrip as Sea } from "@/ludicrous/sea/strip";
import "@/ludicrous/sea/strip.css";
import type { Time } from "@/theme/time-of-day";

/**
 * Ludicrous's sea strip: Kingdom's own, the same in every theme. Whoever shows it decides by their theme's level; a
 * `held` strip (a small preview among many) never moves.
 */
export function SeaStrip({ time, held = false }: { time: Time; held?: boolean }) {
  const root = useRef<HTMLDivElement>(null);
  const sea = useRef<Sea | null>(null);
  useEffect(() => {
    sea.current = startSeaStrip(root.current!, { held });
    return () => { sea.current?.stop(); sea.current = null; };
  }, [held]);
  // Runs after the effect above, so it also gives a new strip its first time.
  useEffect(() => { sea.current?.setTime(time); }, [time, held]);
  return <div ref={root} className="sea-strip" aria-hidden="true" />;
}
