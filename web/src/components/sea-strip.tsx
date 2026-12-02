import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { startSeaStrip, type SeaStrip as Sea } from "@/ludicrous/sea/strip";
import "@/ludicrous/sea/strip.css";
import type { Time } from "@/theme/time-of-day";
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

/**
 * Ludicrous's sea strip: Kingdom's own, the same in every theme. Whoever shows it decides by their theme's level. A
 * `playable` strip (under a page header) is the button that opens Rexie Ahoy: Rexie rows out of it into the game, and
 * it holds still while the game covers it. A `held` one (a small preview among many) never moves.
 */
export function SeaStrip({ time, held = false, playable = false }: { time: Time; held?: boolean; playable?: boolean }) {
  const root = useRef<HTMLDivElement>(null);
  const sea = useRef<Sea | null>(null);
  const [playing, setPlaying] = useState(false), [covered, setCovered] = useState(false);
  useEffect(() => {
    sea.current = startSeaStrip(root.current!);
    return () => { sea.current?.stop(); sea.current = null; };
  }, []);
  useEffect(() => { sea.current?.setTime(time); }, [time]);
  useEffect(() => { sea.current?.setHeld(held || covered); }, [held, covered]);

  const strip = <div ref={root} className="sea-strip" aria-hidden="true" />;
  if (!playable) return strip;
  return <div className="sea-strip-playable">
    {strip}
    <button type="button" className="sea-strip-play" onClick={() => setPlaying(true)}>
      <span className="sea-strip-label">Play Rexie Ahoy</span>
    </button>
    {playing && <Suspense fallback={null}><RexieAhoy from={root} onShown={() => setCovered(true)} onClose={() => { setPlaying(false); setCovered(false); }} /></Suspense>}
  </div>;
}
