// What Rexie Ahoy remembers in this browser: the best haul, and whether sound is on (off until chosen). Storage that
// can't be read or written forgets quietly (lib/stored.ts): the game plays the same.
import { readStored, writeStored } from "@/lib/stored";

const keys = { best: "kingdom:ahoy:best", sound: "kingdom:ahoy:sound" };
const read = (key: string) => readStored(() => localStorage, key);
const write = (key: string, value: string) => writeStored(() => localStorage, key, value);

export const readBest = () => Math.max(0, Math.floor(Number(read(keys.best))) || 0);
export const keepBest = (gold: number) => write(keys.best, String(gold));
export const readSound = () => read(keys.sound) === "on";
export const keepSound = (on: boolean) => write(keys.sound, on ? "on" : "off");
