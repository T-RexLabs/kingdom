import type { ResolvedThemeManifest } from "./contract";

// Ludicrous's ornament sets: the card corner (drawn at the top left; the bottom right is the same turned round) and the
// rule under the page label, for each set a theme can name. A single-colour set is a mask, filled with the theme's
// ornament colour by ludicrous.css, so it follows the theme and the time of day; the cord is a picture in the ship's
// own colours, given the sea strip's grade for the time. Window draws its title bar and progress bar in CSS; only its
// title-bar buttons are a picture, the classic grey every old desktop gave them.

export type OrnamentSet = ResolvedThemeManifest["surfaces"]["ornamentSet"];

const f = (n: number) => +n.toFixed(2);
const svg = (w: number, h: number, body: string) => `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" fill="none">${body}</svg>`;
const dataURL = (markup: string) => `url("data:image/svg+xml,${encodeURIComponent(markup)}")`;
/** A mask's ink: only its opacity counts. */
const INK = "#000";

type Point = readonly [number, number];
/** A polyline's length and a way to find the point (and its direction) any distance along it. */
function measure(points: readonly Point[]) {
  const segs: { x0: number; y0: number; x1: number; y1: number; len: number; start: number; a: number }[] = [];
  let total = 0;
  for (let i = 0; i < points.length - 1; i++) {
    const [x0, y0] = points[i], [x1, y1] = points[i + 1], len = Math.hypot(x1 - x0, y1 - y0);
    segs.push({ x0, y0, x1, y1, len, start: total, a: Math.atan2(y1 - y0, x1 - x0) });
    total += len;
  }
  const at = (d: number) => {
    const s = segs.find((g) => d <= g.start + g.len) ?? segs[segs.length - 1], u = s.len ? (d - s.start) / s.len : 0;
    return { x: s.x0 + (s.x1 - s.x0) * u, y: s.y0 + (s.y1 - s.y0) * u, a: s.a };
  };
  return { total, at };
}
const pathOf = (points: readonly Point[]) => "M" + points.map(([x, y]) => `${f(x)} ${f(y)}`).join("L");
/** An L round the top-left corner: down the left side, a quarter circle of radius r, along the top. */
function bend(at: number, r: number, len: number): Point[] {
  const pts: Point[] = [[at, at + r + len], [at, at + r]];
  for (let i = 1; i < 16; i++) { const a = Math.PI - (i / 16) * (Math.PI / 2); pts.push([at + r + Math.cos(a) * r, at + r - Math.sin(a) * r]); }
  return pts.concat([[at + r, at], [at + r + len, at]]);
}

/** The ship's colours (the homepage's W-11), sampled from its yard-arms, rail and portholes. */
const SHIP = { gold: "#ecb34a", shade: "#d39a33", ink: "#182633", glass: "#25818a", ring: "#f5c44d", glint: "#bfe3dc" };
let uid = 0;

/**
 * A cord drawn as part of the ship: the ship's gold with a shade along its lower side, outlined in the ship's ink, its
 * lay drawn as fine ink twists, and each end finished like the ship's yard-arms, with two rounded gold caps.
 */
function cord(points: readonly Point[], w = 3.6): string {
  const id = `cord${uid++}`, d = pathOf(points), { total, at } = measure(points), half = w / 2, capLen = 4.6;
  const twists: string[] = [];
  for (let dist = capLen + 1.6; dist <= total - capLen - 1.2; dist += 2.4) {
    const { x, y, a } = at(dist), tx = Math.cos(a), ty = Math.sin(a), nx = -ty, ny = tx;
    twists.push(`M${f(x - nx * half - tx * .9)} ${f(y - ny * half - ty * .9)}Q${f(x + tx * .25)} ${f(y + ty * .25)} ${f(x + nx * half + tx * .9)} ${f(y + ny * half + ty * .9)}`);
  }
  // The shade: a thinner line along the cord's lower (outer) side.
  let walked = 0;
  const shade = points.map(([x, y], i) => {
    if (i > 0) walked += Math.hypot(x - points[i - 1][0], y - points[i - 1][1]);
    const { a } = at(Math.min(total, walked)), nx = -Math.sin(a), ny = Math.cos(a);
    return [x + nx * half * .45, y + ny * half * .45] as const;
  });
  // Caps like a yard-arm's end: two rounded gold bands, the outer one rounder.
  const cap = (dist: number, dir: 1 | -1) => ([[0, 2.2, 1.2], [2.6, 2, .7]] as const).map(([from, len, r]) => {
    const s = at(dir > 0 ? dist + from : dist - from - len), cx = s.x + Math.cos(s.a) * len / 2, cy = s.y + Math.sin(s.a) * len / 2;
    return `<rect x="${f(cx - len / 2)}" y="${f(cy - (half + 1.1))}" width="${len}" height="${f(w + 2.2)}" rx="${r}" transform="rotate(${f((s.a * 180) / Math.PI)} ${f(cx)} ${f(cy)})" fill="${SHIP.gold}" stroke="${SHIP.ink}" stroke-width=".8"/>`;
  }).join("");
  return `<defs><mask id="${id}" maskUnits="userSpaceOnUse"><path d="${d}" stroke="#fff" stroke-width="${f(w)}" stroke-linejoin="round"/></mask></defs>`
    + `<path d="${d}" stroke="${SHIP.ink}" stroke-width="${f(w + 1.6)}" stroke-linejoin="round"/>`
    + `<path d="${d}" stroke="${SHIP.gold}" stroke-width="${f(w)}" stroke-linejoin="round"/>`
    + `<path d="${pathOf(shade)}" stroke="${SHIP.shade}" stroke-width="${f(w * .42)}" stroke-linejoin="round" mask="url(#${id})"/>`
    + `<path d="${twists.join("")}" stroke="${SHIP.ink}" stroke-width=".6" stroke-linecap="round" mask="url(#${id})" opacity=".8"/>`
    + cap(0, 1) + cap(total, -1);
}
/** A porthole as on the ship's hull: a gold ring round teal glass, outlined in the ship's ink. */
const porthole = (x: number, y: number, r = 5.4) => `<circle cx="${x}" cy="${y}" r="${r}" fill="${SHIP.ring}" stroke="${SHIP.ink}" stroke-width=".9"/><circle cx="${x}" cy="${y}" r="${f(r * .62)}" fill="${SHIP.glass}" stroke="${SHIP.ink}" stroke-width=".8"/><path d="M${f(x - r * .3)} ${f(y - r * .22)}q${f(r * .2)} ${f(-r * .2)} ${f(r * .44)} ${f(-r * .2)}" stroke="${SHIP.glint}" stroke-width=".8" stroke-linecap="round" opacity=".8"/>`;

/** A line from (x0, y0) to (x1, y1), `w` thick at its start and tapering to a point at its end. */
const taper = (x0: number, y0: number, x1: number, y1: number, w: number) => { const a = Math.atan2(y1 - y0, x1 - x0), nx = -Math.sin(a) * w / 2, ny = Math.cos(a) * w / 2; return `<path d="M${f(x0 + nx)} ${f(y0 + ny)}L${f(x1)} ${f(y1)}L${f(x0 - nx)} ${f(y0 - ny)}Z" fill="${INK}"/>`; };
/** A lozenge centred on (x, y), `r` from centre to point. */
const lozenge = (x: number, y: number, r: number) => `<path d="M${f(x)} ${f(y - r)}L${f(x + r)} ${f(y)}L${f(x)} ${f(y + r)}L${f(x - r)} ${f(y)}Z" fill="${INK}"/>`;
/** A small crown, its base centred on (x, y), `s` wide. */
const crown = (x: number, y: number, s: number) => `<g transform="translate(${x} ${y}) scale(${f(s / 20)})" fill="${INK}"><path d="M-9 0L-10 -9L-4.6 -4.4L0 -11L4.6 -4.4L10 -9L9 0Z"/><circle cx="-10" cy="-10.4" r="1.5"/><circle cx="0" cy="-12.4" r="1.6"/><circle cx="10" cy="-10.4" r="1.5"/><rect x="-9" y="1" width="18" height="2" rx=".5"/></g>`;
/** A four-pointed sparkle centred on (x, y), its points `r` out; `k` how full its waist is. */
const sparkle = (x: number, y: number, r: number, k = 0.2) => { const q = r * k; return `<path fill="${INK}" d="M${f(x)} ${f(y - r)}C${f(x + q * .3)} ${f(y - q)} ${f(x + q)} ${f(y - q * .3)} ${f(x + r)} ${f(y)}C${f(x + q)} ${f(y + q * .3)} ${f(x + q * .3)} ${f(y + q)} ${f(x)} ${f(y + r)}C${f(x - q * .3)} ${f(y + q)} ${f(x - q)} ${f(y + q * .3)} ${f(x - r)} ${f(y)}C${f(x - q)} ${f(y - q * .3)} ${f(x - q * .3)} ${f(y - q)} ${f(x)} ${f(y - r)}Z"/>`; };
/** A through-hole pad: a copper ring round its drill hole (the hole left clear, so the card shows through). */
const pad = (x: number, y: number, r = 1.9) => `<circle cx="${f(x)}" cy="${f(y)}" r="${f(r * .7)}" stroke="${INK}" stroke-width="${f(r * .6)}"/>`;

/**
 * Every rule is drawn in the same box: it starts flush with the page label's left edge, and its line runs along `AXIS`,
 * so ludicrous.css can set any set the same distance under the label. Anything raised off the line (the crown, the
 * sparkle, the porthole) fits above it.
 */
const RULE = { width: 88, height: 14, axis: 9 } as const;
const rule = (body: string) => svg(RULE.width, RULE.height, body);

/** Each set's card corner (46×46) and rule. */
const drawings: Record<OrnamentSet, { corner: string; rule: string }> = {
  cord: {
    corner: svg(46, 46, cord(bend(5.5, 8, 25))),
    rule: rule(cord([[1, 9], [37, 9]], 2.4) + cord([[51, 9], [87, 9]], 2.4) + porthole(44, 9, 4.2)),
  },
  gilt: {
    corner: svg(46, 46, taper(4, 4, 40, 4, 1.3) + taper(4, 4, 4, 40, 1.3) + taper(8, 8, 30, 8, .7) + taper(8, 8, 8, 30, .7) + lozenge(8, 8, 3.2)),
    rule: rule(taper(36, 9, 1, 9, 1.2) + taper(52, 9, 87, 9, 1.2) + lozenge(38, 9, 1.7) + lozenge(50, 9, 1.7) + crown(44, 8.6, 8.5)),
  },
  stars: {
    corner: svg(46, 46, `<path d="M4.5 18A13.5 13.5 0 0 1 18 4.5" stroke="${INK}" stroke-width="1" stroke-linecap="round"/>` + sparkle(8.5, 8.5, 5)
      + [0, 1, 2, 3, 4].map((i) => `<circle cx="4.5" cy="${22 + i * 4}" r=".8" fill="${INK}" opacity="${f(1 - i * .18)}"/><circle cx="${22 + i * 4}" cy="4.5" r=".8" fill="${INK}" opacity="${f(1 - i * .18)}"/>`).join("")),
    rule: rule(`<path d="M6 9H37M51 9H82" stroke="${INK}" stroke-width="1" stroke-linecap="round"/>` + sparkle(44, 9, 5) + `<circle cx="2" cy="9" r="1.1" fill="${INK}"/><circle cx="86" cy="9" r="1.1" fill="${INK}"/>`),
  },
  circuit: {
    corner: (() => {
      // Parallel traces keep their pitch round the bend: each 45-degree run sits one pitch further in.
      const pitch = 4.6, run = (i: number) => { const o = 5 + i * pitch, diag = 18 + i * pitch * Math.SQRT2, end = 36 - i * 5; return { o, c: diag - 2 * o, end }; };
      const traces = [0, 1].map((i) => { const { o, c, end } = run(i); return `<path d="M${f(o)} ${end}V${f(o + c)}L${f(o + c)} ${f(o)}H${end}"/>`; }).join("");
      return svg(46, 46, `<g stroke="${INK}" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">${traces}</g>` + [0, 1].map((i) => { const { o, end } = run(i); return pad(o, end) + pad(end, o); }).join(""));
    })(),
    // Two traces on either side of the line, stepping down one pitch halfway along.
    rule: rule(`<g stroke="${INK}" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 4.6H39.8L42.8 7.6H83.5"/><path d="M4.5 8.4H38.2L41.2 11.4H83.5"/></g>` + pad(2.3, 4.6, 1.6) + pad(2.3, 8.4, 1.6) + pad(85.7, 7.6, 1.6) + pad(85.7, 11.4, 1.6)),
  },
  window: {
    // The title bar's three buttons (minimise, maximise, close), bevelled in the classic grey.
    corner: svg(25, 7, `<g shape-rendering="crispEdges">${[0, 9, 18].map((x) => `<rect x="${x}" y="0" width="7" height="7" fill="#d4d0c8"/><path d="M${x + .5} 7V.5H${x + 7}" stroke="#ffffff"/><path d="M${x} 6.5H${x + 6.5}V0" stroke="#404040"/>`).join("")}<path d="M2 5H5" stroke="#000"/><path d="M11.5 2.5H13.5V4.5H11.5Z" stroke="#000"/><path d="M20 2L23 5M23 2L20 5" stroke="#000"/></g>`),
    rule: "",
  },
};

/** The CSS custom properties that hand a theme's set to ludicrous.css. */
export function ornamentSetProperties(set: OrnamentSet): Record<string, string> {
  const { corner, rule } = drawings[set];
  return {
    "--ornament-corner": dataURL(corner),
    "--ornament-rule": rule ? dataURL(rule) : "none",
  };
}
