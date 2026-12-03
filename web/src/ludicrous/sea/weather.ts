// The sea's five weathers, the homepage's (its scene.weather, scene.skyGrade and scene.tint.weather, cut to what Kingdom
// reads): how its waves pass and stand, how its sky is graded, and how much darker the scene is. The sea strip keeps
// fair weather; Rexie Ahoy's sea goes through them all. Pure, no DOM access.
import type { Time } from "@/theme/time-of-day";

export const weathers = ["storm", "rain", "cloudy", "hazy", "fair"] as const;
export type Weather = (typeof weathers)[number];

interface Conditions {
  /** How fast the near waves and the swells pass (the homepage's world units a second). */
  near: number;
  swells: number;
  /** How tall the swells stand (Hazy's glassy sea, a share of their picture), and how far the rough waves have taken
   *  over from the calm ones (Rain and the Storm). */
  swell: number;
  rough: number;
  /**
   * The sky. The clear skies are painted fair: in Hazy and Cloudy a veil of the sky's own mean colour lies over them
   * (`veil`, 0–1), and under Cloudy's the sky also greys (`saturate`, `brightness`, as CSS filters), so the day reads
   * overcast and not sunny with clouds pasted on. Rain and the Storm have skies of their own.
   */
  sky: { saturate: number; brightness: number; veil: number };
  /** How much darker heavy weather makes the scene, on top of its grade for the time of day (a brightness factor). */
  dim: number;
}

export const weather: Record<Weather, Conditions> = {
  storm: { near: 120, swells: 44, swell: 1, rough: 1, sky: { saturate: 1, brightness: 1, veil: 0 }, dim: 0.8 },
  rain: { near: 68, swells: 25, swell: 1, rough: 1, sky: { saturate: 1, brightness: 1, veil: 0 }, dim: 0.88 },
  cloudy: { near: 52, swells: 19, swell: 1, rough: 0, sky: { saturate: 0.45, brightness: 0.9, veil: 0.6 }, dim: 0.96 },
  hazy: { near: 16, swells: 6, swell: 0.4, rough: 0, sky: { saturate: 0.8, brightness: 1.02, veil: 0.55 }, dim: 1 },
  fair: { near: 44, swells: 16, swell: 1, rough: 0, sky: { saturate: 1, brightness: 1, veil: 0 }, dim: 1 },
};

/** The skies: a clear one for each time of day, and Rain's overcast and the Storm's, each graded for dusk and night. */
export type SkyName = Time | `${"overcast" | "storm"}${"" | "-dusk" | "-night"}`;

/** The sky for a weather at a time: the time's clear sky in Fair, Hazy and Cloudy; overcast in Rain; the storm's. */
export function skyFor(w: Weather, t: Time): SkyName {
  if (w !== "rain" && w !== "storm") return t;
  const base = w === "rain" ? "overcast" : "storm";
  return t === "day" ? base : `${base}-${t}`;
}
