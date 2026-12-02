// Rexie in his boat, for the canvas (the homepage's RexieAhoy.astro): the doodle at twice its size (drawn sharp at any
// scale), in his day colours (a picture drawn as an image can't read the page's properties), his lines a little heavier
// to stand with the game's sprites; the boat's hull and the oar's blade in wood (empty, they'd vanish under water), and
// without the doodle's own ripples (the game has its sea). Each edit must find what it changes: a redrawn doodle that
// no longer has it fails its test, not the picture.
import doodle from "./art/rexie-rowing.svg?raw";

function edit(svg: string, pattern: RegExp, to: string | ((...m: string[]) => string), count = 1) {
  const found = svg.match(new RegExp(pattern, pattern.flags.includes("g") ? pattern.flags : `${pattern.flags}g`))?.length ?? 0;
  if (found !== count) throw new Error(`Rexie Ahoy: the rowing doodle has ${found} of ${pattern}, not ${count}`);
  // Two calls, as TypeScript's replace() takes a string or a function, not a value that may be either.
  return typeof to === "string" ? svg.replace(pattern, to) : svg.replace(pattern, to);
}

let rexie = edit(doodle, /(<svg[^>]*) width="(\d+)" height="(\d+)"/, (_, svg, w, h) => `${svg} width="${Number(w) * 2}" height="${Number(h) * 2}"`);
rexie = edit(rexie, / style="color:#[0-9a-f]+"/i, ' color="#213f43"');
rexie = edit(rexie, /<title>.*?<\/title>/, "<style>.rx-body{fill:#f6f1e4}.rx-crown{fill:#d8b36a}.rx-wood{fill:#c08a52}</style>");
rexie = edit(rexie, /class="rx-line"( d="M (?:90,392|536,470) )/g, 'class="rx-line rx-wood"$1', 2);
rexie = edit(rexie, /<path class="rx-line" d="M 40,506 [^>]*\/>\s*/, "");
rexie = rexie.replace(/stroke-width="([\d.]+)"/g, (_, w) => `stroke-width="${(Number(w) * 1.4).toFixed(2)}"`);
const [, width, height] = rexie.match(/<svg[^>]* width="(\d+)" height="(\d+)"/)!;

// Rowing: a stroke of the oar in `strokes` frames, the first his rest (the doodle as drawn). The oar (its shaft and
// blade) turns about the oarlock, where it crosses the gunwale: back through the water (the blade going back pulls the
// boat on), lifted clear as it swings forward, then dipped in again; his arm reaching for the end of the shaft.
rexie = edit(rexie, /<path class="rx-line" d="M 404,320 L 548,484"[^>]*\/>\s*<path class="rx-line rx-wood" d="M 536,470 [^>]*\/>/, (m) => `<g data-oar>${m}</g>`);
rexie = edit(rexie, /<path class="rx-line" d="M 367\.44,296\.75 q 30,16 52,40"/, '<path class="rx-line" d="ARM"');
const oarlock = [467, 392], shoulder = [367.44, 296.75], hand = [419.44, 336.75], strokes = 12;

/** The stroke's frames, as SVG data URLs, and their size (px). */
export const rowing = {
  width: Number(width),
  height: Number(height),
  frames: Array.from({ length: strokes }, (_, i) => {
    const u = i / strokes;
    const [angle, lift] = u < 0.35 ? [34 * (u / 0.35), 0]
      : u < 0.75 ? [34 - 62 * ((u - 0.35) / 0.4), 30 * Math.sin((Math.PI * (u - 0.35)) / 0.4)]
      : [-28 + 28 * ((u - 0.75) / 0.25), 0];
    // The hand, turned with the oar; the arm's bend turned and stretched to match (as the doodle's: a quarter-turn curve).
    const a = (angle * Math.PI) / 180, [hx, hy] = [hand[0] - oarlock[0], hand[1] - oarlock[1]];
    const to = [oarlock[0] + hx * Math.cos(a) - hy * Math.sin(a) - shoulder[0], oarlock[1] + hx * Math.sin(a) + hy * Math.cos(a) - lift - shoulder[1]];
    const from = [hand[0] - shoulder[0], hand[1] - shoulder[1]], bend = [30, 16];
    // The similarity taking the doodle's arm to this one, applied to its bend (complex division and multiplication).
    const n = from[0] ** 2 + from[1] ** 2, r = [(to[0] * from[0] + to[1] * from[1]) / n, (to[1] * from[0] - to[0] * from[1]) / n];
    const c = [r[0] * bend[0] - r[1] * bend[1], r[0] * bend[1] + r[1] * bend[0]];
    const arm = `M ${shoulder.join(",")} q ${c.map((v) => v.toFixed(2)).join(",")} ${to.map((v) => v.toFixed(2)).join(",")}`;
    const svg = rexie.replace('d="ARM"', `d="${arm}"`)
      .replace("<g data-oar>", `<g transform="translate(0 ${(-lift).toFixed(2)}) rotate(${angle.toFixed(2)} ${oarlock.join(" ")})">`);
    return `data:image/svg+xml,${encodeURIComponent(svg)}`;
  }),
};
