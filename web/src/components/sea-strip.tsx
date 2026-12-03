import { lazy, Suspense, useEffect, useEffectEvent, useId, useRef, useState, type CSSProperties, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { startSeaStrip, type SeaStrip as Sea } from "@/ludicrous/sea/strip";
import { nextBottleLine } from "@/ludicrous/sea/bottle-lines";
import type { ShipWork } from "@/ludicrous/sea/work";
import "@/ludicrous/sea/strip.css";
import type { Time } from "@/theme/time-of-day";
import { dashboardSnapshotQuery } from "@/api/hooks";
import { useShipWork } from "@/features/runs/use-ship-work";
import { useTypedWord } from "@/hooks/use-typed-word";
import { useRoleIdentity } from "@/theme";
import { Button } from "@/components/ui/button";
import { Modal, ModalFooter } from "@/components/ui/modal";

// Loaded only when someone opens it: the game, its art and its sound stay out of the app until then. If it can't be
// loaded (offline, or a tab open across an update), the dialog says so instead.
const RexieAhoy = lazy(() => import("@/features/ahoy/rexie-ahoy").catch(() => ({ default: Unavailable })));

function Unavailable({ onClose }: { onClose: () => void }) {
  return <Modal open onClose={onClose} title="Rexie Ahoy" size="sm" footer={<ModalFooter><Button type="button" onClick={onClose}>Close</Button></ModalFooter>}>
    <p className="text-sm text-foreground-muted">The game couldn't be loaded. Check your connection, then reload Kingdom to try again.</p>
  </Modal>;
}

/** A playable strip's parts for its message in a bottle (ludicrous/sea/bottle.ts). */
interface BottleRefs { button: RefObject<HTMLButtonElement | null>; home: RefObject<HTMLButtonElement | null>; surfaced: () => void }

/**
 * The sea in `root`, for as long as it's mounted: at `time`, held still while `held`, with Rexie posed for `work`. A
 * playable strip passes its `bottle` parts.
 */
function useSea(root: RefObject<HTMLDivElement | null>, { time, held, work, bottle }: {
  time: Time; held: boolean; work: ShipWork; bottle?: BottleRefs;
}) {
  const sea = useRef<Sea | null>(null);
  const surfaced = useEffectEvent(() => bottle?.surfaced());
  const button = bottle?.button, home = bottle?.home;
  useEffect(() => {
    const parts = button?.current && home?.current ? { button: button.current, home: home.current, surfaced } : undefined;
    sea.current = startSeaStrip(root.current!, parts);
    return () => { sea.current?.stop(); sea.current = null; };
  }, [root, button, home]);
  // The work before the time, so Rexie's first pose is already the work's (the time is what first shows him).
  useEffect(() => { sea.current?.setWork(work); }, [work]);
  useEffect(() => { sea.current?.setTime(time); }, [time]);
  useEffect(() => { sea.current?.setHeld(held); }, [held]);
  return sea;
}

/**
 * Ludicrous's sea strip: Kingdom's own, the same in every theme. Whoever shows it decides by their theme's level. A
 * `playable` strip (under a page header) opens Rexie Ahoy, shows the crew's work in Rexie's pose and now and then
 * floats a message in a bottle; a `held` one (a small preview among many) never moves, and Rexie rests.
 */
export function SeaStrip({ time, held = false, playable = false }: { time: Time; held?: boolean; playable?: boolean }) {
  return playable ? <PlayableSeaStrip time={time} /> : <QuietSeaStrip time={time} held={held} />;
}

function QuietSeaStrip({ time, held }: { time: Time; held: boolean }) {
  const root = useRef<HTMLDivElement>(null);
  useSea(root, { time, held, work: "resting" });
  return <div ref={root} className="sea-strip" aria-hidden="true" />;
}

/**
 * The strip under a page header: the button that opens Rexie Ahoy (also by typing "ahoy"; Rexie rows out of it into
 * the game, and it holds still while the game covers it), and the message in a bottle's button and note.
 */
function PlayableSeaStrip({ time }: { time: Time }) {
  const root = useRef<HTMLDivElement>(null), play = useRef<HTMLButtonElement>(null), bottle = useRef<HTMLButtonElement>(null);
  const [playing, setPlaying] = useState(false), [covered, setCovered] = useState(false);
  const [note, setNote] = useState<{ at: number; line: string } | null>(null);
  const queryClient = useQueryClient(), reviewer = useRoleIdentity("reviewer").name;
  // The workspace's snapshot is read as a bottle surfaces, so its message is ready the moment it's opened.
  const sea = useSea(root, {
    time, held: covered, work: useShipWork(),
    bottle: { button: bottle, home: play, surfaced: () => void queryClient.prefetchQuery(dashboardSnapshotQuery) },
  });
  const startPlaying = () => {
    setNote(null);
    setPlaying(true);
  };
  useTypedWord("ahoy", startPlaying);

  function openBottle() {
    const at = sea.current?.openBottle();
    if (at === undefined) return;
    setNote({ at, line: nextBottleLine(reviewer, queryClient.getQueryData(dashboardSnapshotQuery.queryKey)) });
  }

  return <div className="sea-strip-playable">
    <div ref={root} className="sea-strip" aria-hidden="true" />
    <button ref={play} type="button" className="sea-strip-play" onClick={startPlaying}>
      <span className="sea-strip-label">Play Rexie Ahoy</span>
    </button>
    <button ref={bottle} type="button" className="sea-strip-bottle" aria-label="Open the message in the bottle" onClick={openBottle} />
    {note && <BottleNote at={note.at} line={note.line} onClose={(refocus) => { setNote(null); if (refocus) play.current?.focus(); }} />}
    {playing && <Suspense fallback={null}><RexieAhoy from={root} onShown={() => setCovered(true)} onClose={() => { setPlaying(false); setCovered(false); }} /></Suspense>}
  </div>;
}

/**
 * The message from a bottle, unrolled over the strip above where it was opened (`at`, px across the strip), kept
 * inside it. The focus goes to its Close button, which a screen reader announces with the line. Close, Escape (unless
 * something else took it) or a press anywhere else rolls it up; the focus, if it was in the note, goes back to the
 * strip.
 */
function BottleNote({ at, line, onClose }: { at: number; line: string; onClose: (refocus: boolean) => void }) {
  const note = useRef<HTMLDivElement>(null), close = useRef<HTMLButtonElement>(null), lineId = useId();
  const dismiss = useEffectEvent(onClose);
  useEffect(() => {
    close.current?.focus();
    const within = () => note.current?.contains(document.activeElement) ?? false;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape" && !e.defaultPrevented) dismiss(within()); };
    const onPress = (e: PointerEvent) => { if (!note.current?.contains(e.target as Node)) dismiss(false); };
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPress, true);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPress, true);
    };
  }, []);
  return <div ref={note} className="sea-bottle-note" style={{ "--at": `${at}px` } as CSSProperties}>
    <p id={lineId}>{line}</p>
    <button ref={close} type="button" className="sea-bottle-note-close" aria-describedby={lineId} onClick={() => onClose(true)}>Close</button>
  </div>;
}
