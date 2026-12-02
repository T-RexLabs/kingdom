// What Rexie Ahoy remembers in this browser: the best haul, and whether sound is on (off until chosen). Storage that
// can't be read or written (a private window, blocked site data) forgets quietly: the game plays the same.
const keys = { best: "kingdom:ahoy:best", sound: "kingdom:ahoy:sound" };

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function write(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Forgotten: see above.
  }
}

export const readBest = () => Math.max(0, Math.floor(Number(read(keys.best))) || 0);
export const keepBest = (gold: number) => write(keys.best, String(gold));
export const readSound = () => read(keys.sound) === "on";
export const keepSound = (on: boolean) => write(keys.sound, on ? "on" : "off");
