// The sea strip: a strip-sized slice of the homepage's Living Sea (its swells, its calm near waves, the ship riding them
// with Rexie on the bowsprit, the bow's spray and the gulls) under the homepage's sky for the time of day, Rexie posed
// for what the crew's Missions are up to (work.ts). One
// requestAnimationFrame loop moves it while it is on screen, the tab is visible and motion isn't reduced; otherwise it
// holds still, as a held strip does (a small preview, or the strip under Rexie Ahoy while it's open). The scene's grade
// for the time of day comes from ornament-sets.css (--sea-grade), which grades the ornament cord the same way. The
// layout is the homepage's world, scaled so the band from the mast tops to the waterline fills the strip's height, with
// the ship's middle `shipAcross` of the way across.
import { scene } from "./scene";
import { rexieLayout, seaStrip, shipLayout, sprayCopies, sprayLayout, type RexiePose, type Strip } from "./geometry";
import { advance, still, stripTransform, shipFrame, type Travel } from "./motion";
import { startSpray } from "./spray";
import { startBottle, type BottleParts } from "./bottle";
import { placeSky } from "./sky";
import { skyURLs, type FxName } from "./art";
import type { Time } from "@/theme/time-of-day";
import swellsURL from "./art/swells.avif";
import nearURL from "./art/waves-calm.avif";
import shipBackURL from "./art/ship-back.avif";
import shipFrontURL from "./art/ship-front.avif";
import sprayLargeURL from "./art/spray-large.avif";
import sprayMediumURL from "./art/spray-medium.avif";
import spraySmallURL from "./art/spray-small.avif";
import dropletsURL from "./art/droplets.avif";
import washLargeURL from "./art/wash-large.avif";
import washMediumURL from "./art/wash-medium.avif";
import washSmallURL from "./art/wash-small.avif";
import spyglass from "./art/rexie-spyglass.svg?raw";
import dozing from "./art/rexie-dozing.svg?raw";
import fishing from "./art/rexie-fishing.svg?raw";
import proud from "./art/rexie-proud.svg?raw";
import surprised from "./art/rexie-surprised.svg?raw";
import { rexiePose, type ShipWork } from "./work";

const spray: Partial<Record<FxName, string>> = {
  "spray-large": sprayLargeURL, "spray-medium": sprayMediumURL, "spray-small": spraySmallURL, droplets: dropletsURL,
  "wash-large": washLargeURL, "wash-medium": washMediumURL, "wash-small": washSmallURL,
};
/** Rexie's doodles, sized by the strip and coloured by its stylesheet. */
const doodles: Record<RexiePose, string> = { spyglass, dozing, fishing, proud, surprised };
const doodle = (raw: string) => raw
  .replace(/ width="\d+" height="\d+"/, "")
  .replace(/ style="color:#[0-9a-f]+"/i, "")
  .replace(/<title>.*?<\/title>/, "");
/** Draws Rexie's doodle in `root` as the homepage does: lines weighted to the ship's pen; the strip mirrors him to face the bow. */
const drawRexie = (root: HTMLElement, raw: string) => {
  root.innerHTML = doodle(raw);
  for (const line of root.querySelectorAll<SVGElement>("[stroke-width]")) {
    line.style.strokeWidth = `calc(${line.getAttribute("stroke-width")}px * var(--rx-weight))`;
  }
};

/** Where the ship's middle sits across the strip. */
const shipAcross = 0.3;
/** Rexie changing pose: out, and back in his new one, over `fade` s each way. */
const repose = { fade: 0.15 };
/** A few gulls circling over the bow: where each circles (shares of the flock's box), its wingbeat (s) and phase. */
const flock = [[0.12, 0.5, 0.9, 0], [0.42, 0.2, 1.02, 0.31], [0.7, 0.62, 1.14, 0.62], [0.9, 0.3, 0.9, 0.93]] as const;
const gull = `<svg class="sea-gull" viewBox="0 0 18 18" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path class="up" d="M0 9Q4.5 4.5 9 9Q13.5 4.5 18 9"/><path class="level" d="M0 9Q4.5 7.5 9 9Q13.5 7.5 18 9"/><path class="down" d="M0 12Q4.5 8 9 9Q13.5 8 18 12"/></svg>`;

const el = (cls: string, style = "") => {
  const div = document.createElement("div");
  div.className = cls;
  div.style.cssText = style;
  return div;
};
const picture = (src: string, cls: string, style = "") => {
  const img = document.createElement("img");
  Object.assign(img, { src, alt: "", className: cls, decoding: "async" });
  img.style.cssText = style;
  return img;
};

export interface SeaStrip {
  /** Show a time of day, first when the strip starts: its sky, Rexie's pose, and the gulls (who roost at night). */
  setTime(time: Time): void;
  /** Show what the crew's Missions are up to (work.ts): Rexie's pose, and his hop while one waits for you. */
  setWork(work: ShipWork): void;
  /** Open the message in a bottle afloat, if one is: where it left the water (px across the strip). */
  openBottle(): number | undefined;
  /** Hold the strip still where it is (or let it move again). */
  setHeld(held: boolean): void;
  /** Stop moving and let go of the strip. */
  stop(): void;
}

/**
 * Builds the sea in `root` (an empty, sized element) and moves it. It shows nothing until given a time. A playable
 * strip passes the parts for its message in a bottle (bottle.ts).
 */
export function startSeaStrip(root: HTMLElement, bottleParts?: BottleParts): SeaStrip {
  const sky = el("sea-sky"), world = el("sea-world");
  const swellRow = el("sea-row"), nearRow = el("sea-row");
  const ship = el("sea-ship", shipLayout.style);
  const rexie = el("sea-rexie");
  ship.append(picture(shipBackURL, "sea-layer"), picture(shipFrontURL, "sea-layer"), rexie);
  const [gx, gy, gw, gh] = scene.gulls.box;
  const gulls = el("sea-gulls", `left:${(gx / scene.world.w) * 100}%;top:${(gy / scene.world.h) * 100}%;width:${(gw / scene.world.w) * 100}%;height:${(gh / scene.world.h) * 100}%`);
  gulls.innerHTML = gull.repeat(flock.length);
  gulls.querySelectorAll<SVGElement>(".sea-gull").forEach((bird, i) => {
    const [x, y, beat, phase] = flock[i];
    bird.style.cssText = `left:${x * 100}%;top:${y * 100}%;--beat:${beat}s;--phase:${phase}`;
  });
  const sprays = el("sea-sprays");
  for (const s of sprayLayout()) for (let i = 0; i < sprayCopies(); i++) {
    const img = picture(spray[s.name]!, "sea-splash", s.style);
    img.dataset.splash = s.name;
    sprays.append(img);
  }
  const bottles = el("sea-bottles");
  const bottle = bottleParts && startBottle(bottles, bottleParts);
  world.append(swellRow, ship, gulls, sprays, bottles, nearRow);
  root.append(sky, world);

  let current: Time | undefined, swells: Strip = seaStrip(scene.sea.swells), near: Strip = seaStrip(scene.sea.near);
  const fill = (row: HTMLElement, strip: Strip, src: string) => {
    row.style.cssText = strip.style;
    row.replaceChildren(...Array.from({ length: strip.count }, () => picture(src, "sea-tile")));
  };
  const layout = () => {
    const view = root.clientWidth, height = root.clientHeight;
    if (!current || !view || !height) return;
    const k = height / (scene.band.bottom - scene.band.top), left = view * shipAcross - shipLayout.middle * k;
    world.style.cssText = `width:${scene.world.w * k}px;height:${scene.world.h * k}px;left:${left}px;top:${-scene.band.top * k}px`;
    const from = -left / k, to = (view - left) / k;
    bottle?.view(from, to, k, { left, top: -scene.band.top * k });
    swells = seaStrip(scene.sea.swells, from, to);
    near = seaStrip(scene.sea.near, from, to);
    fill(swellRow, swells, swellsURL);
    fill(nearRow, near, nearURL);
    const url = `url("${skyURLs[current]}")`;
    sky.replaceChildren(...placeSky(current, view, height, k).pieces.map(({ left: x, top: y, width, height: h, mirror, size }) =>
      el(`sea-paint${mirror ? " mirror" : ""}`, `left:${x}px;top:${y}px;width:${width}px;height:${h}px;background-image:${url};background-size:${size[0]}px ${size[1]}px`)));
    draw(travel, 0);
  };

  const thrower = startSpray(sprays.querySelectorAll<HTMLElement>("[data-splash]"));
  let travel: Travel = still;
  const draw = (t: Travel, dt: number) => {
    swellRow.style.transform = stripTransform(swells, t.swells);
    nearRow.style.transform = stripTransform(near, t.near);
    ship.style.transform = shipLayout.transform(shipFrame(t));
    if (dt > 0) {
      thrower.tick(dt, t);
      bottle?.tick(dt, t);
    }
  };

  // Rexie's pose for the work and the time. A change while he's on show fades him out and back in his new pose; the
  // first, or with reduced motion, simply shows it.
  let work: ShipWork = "resting", posed: RexiePose | undefined, reposing: Animation | undefined;
  const drawPose = (pose: RexiePose) => {
    const r = rexieLayout(pose);
    rexie.style.cssText = `${r.style};--rx-weight:${r.weight}`;
    drawRexie(rexie, doodles[pose]);
  };
  const poseRexie = () => {
    if (!current) return;
    const pose = rexiePose(work, current);
    if (pose === posed) return;
    const first = !posed;
    posed = pose;
    reposing?.cancel();
    if (first || reduced.matches) return drawPose(pose);
    const fade = { duration: repose.fade * 1000, easing: "ease-in-out" };
    reposing = rexie.animate([{ opacity: 1 }, { opacity: 0 }], fade);
    reposing.finished.then(() => {
      drawPose(pose);
      reposing = rexie.animate([{ opacity: 0 }, { opacity: 1 }], fade);
    }, () => {}); // cancelled by the next change, which draws its own
  };

  const setTime = (next: Time) => {
    current = next;
    root.dataset.time = next;
    poseRexie();
    layout();
  };
  const setWork = (next: ShipWork) => {
    work = next;
    root.dataset.work = next;
    poseRexie();
  };

  // The loop runs only while the strip is seen and moving is welcome.
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  let raf = 0, last = 0, onScreen = false, held = false;
  const frame = (now: number) => {
    const dt = last ? Math.min((now - last) / 1000, scene.maxStep) : 0;
    last = now;
    travel = advance(travel, dt);
    draw(travel, dt);
    raf = requestAnimationFrame(frame);
  };
  const update = () => {
    const run = !held && onScreen && document.visibilityState === "visible" && !reduced.matches;
    root.toggleAttribute("data-moving", run);
    if (run) {
      if (!raf) {
        last = 0;
        thrower.start();
        raf = requestAnimationFrame(frame);
      }
      return;
    }
    cancelAnimationFrame(raf);
    raf = 0;
    // With reduced motion the sea settles at its still frame; paused off screen, it resumes where it was.
    if (reduced.matches && travel !== still) {
      thrower.end();
      bottle?.end();
      travel = still;
      draw(travel, 0);
    }
  };
  // Entries come oldest first: the last says where the strip is now.
  const seen = new IntersectionObserver((entries) => { onScreen = entries[entries.length - 1].isIntersecting; update(); });
  const sized = new ResizeObserver(layout);
  seen.observe(root);
  sized.observe(root);
  document.addEventListener("visibilitychange", update);
  reduced.addEventListener("change", update);

  return {
    setTime,
    setWork,
    openBottle: () => bottle?.open(),
    setHeld(next) {
      held = next;
      update();
    },
    stop() {
      seen.disconnect();
      sized.disconnect();
      document.removeEventListener("visibilitychange", update);
      reduced.removeEventListener("change", update);
      cancelAnimationFrame(raf);
      raf = 0;
      root.replaceChildren();
    },
  };
}
