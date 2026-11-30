import { times, type Time } from "./time-of-day";

// Paper is a grain tile blended in soft light, which marks dark colors more than light ones. So that the grain stays
// as faint at dusk and night as by day, as on the homepage, those times draw it from a fainter copy of the tile: a
// tile at a share of its opacity, blended the same way, is the same as veiling the grain in each surface's own color,
// whatever that color is.
const grain: Record<Time, number> = { day: 1, dusk: .8, night: .3 };

const drawn = new Map<string, string>();
const drawing = new Map<string, Promise<string | undefined>>();
const key = (url: string, time: Time) => `${grain[time]} ${url}`;

/** The paper tile for a time, if it is ready now: the tile itself by day, a fainter copy once drawn. */
export function readyPaperTile(url: string, time: Time): string | undefined {
  return grain[time] === 1 ? url : drawn.get(key(url, time));
}

/** Draws the fainter copies of a tile for every time, once per tile; `done` hears when the time's copy is ready.
 * The copies live as long as the page, a few small images per theme. A tile that can't be drawn leaves no paper. */
export function preparePaperTiles(url: string, time: Time, done: (tile: string) => void): void {
  for (const other of times) {
    if (readyPaperTile(url, other) || grain[other] === 1) continue;
    const id = key(url, other);
    if (!drawing.has(id)) drawing.set(id, fainter(url, grain[other]).then((tile) => { drawn.set(id, tile); return tile; }, () => undefined));
  }
  void drawing.get(key(url, time))?.then((tile) => { if (tile) done(tile); });
}

function fainter(url: string, opacity: number): Promise<string> {
  return new Promise((resolve, reject) => {
    const image = new Image();
    image.onload = () => {
      const canvas = document.createElement("canvas");
      canvas.width = image.naturalWidth;
      canvas.height = image.naturalHeight;
      const context = canvas.getContext("2d");
      if (!context || !canvas.width) return reject(new Error("The paper tile could not be drawn."));
      context.globalAlpha = opacity;
      context.drawImage(image, 0, 0);
      canvas.toBlob((blob) => blob ? resolve(URL.createObjectURL(blob)) : reject(new Error("The paper tile could not be drawn.")), "image/png");
    };
    image.onerror = () => reject(new Error("The paper tile could not be loaded."));
    image.src = url;
  });
}
