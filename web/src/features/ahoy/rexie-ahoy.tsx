import { type ReactNode, type RefObject, useEffect, useEffectEvent, useId, useRef, useState } from "react";
import { Volume2, VolumeX } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ModalDialog } from "@/components/ui/modal-dialog";
import { useTheme } from "@/theme";
import { startGame, type Game, type Readout } from "./game";
import { startSound, type Sound } from "./sound";
import { fadeAway, rowOut } from "./passage";
import { keepBest, keepSound, readBest, readSound } from "./keep";
import { tuning, type Hazard } from "./tuning";
import "./rexie-ahoy.css";

/** A card over the stage, centred on it (the card is a theme card, with its ornaments; the box places it). */
const Card = ({ children }: { children: ReactNode }) => <div className="ahoy-cardbox"><div className="ahoy-card ui-card">{children}</div></div>;

/** How each run ends, by what ended it. */
const wrecks: Record<Hazard, string> = {
  rock: "Run Aground",
  barrel: "Over a Barrel",
  kraken: "The Kraken Says Hello",
  jellyfish: "Stung!",
  urchin: "Ouch, an Urchin",
  mine: "Mind the Mine",
  swordfish: "En Garde!",
  school: "Schooled",
};
/** How long a card waits before taking focus after a run ends: a dive key pressed as he's wrecked isn't a click. */
const settle = 400;
const { legs } = tuning;

/**
 * Rexie Ahoy, the homepage's game, in a dialog over Kingdom: Rexie rows his boat across a cross-section of the sea; hold
 * to dive under the surface's hazards, let go to come up over the ones below. The canvases are the game's (game.ts);
 * the words over them are here: the gold, the legs, his air, and a card to start, pause and end a run. Sound is off
 * until turned on, and remembered in this browser, as is the best haul. Escape or Back to Port closes it.
 *
 * Opened from the sea strip (`from`), it comes by the passage (passage.ts): Rexie rows out of the strip and into the
 * game; it fades away on the way out. `onShown` is called once the game covers the page, `onClose` once it's gone.
 * Reduced motion skips both.
 */
export default function RexieAhoy({ from, onShown, onClose }: { from?: RefObject<HTMLElement | null>; onShown?: () => void; onClose: () => void }) {
  const { time } = useTheme();
  const titleId = useId();
  const [stage, setStage] = useState<HTMLDivElement | null>(null), sky = useRef<HTMLCanvasElement>(null), world = useRef<HTMLCanvasElement>(null);
  const bar = useRef<HTMLDivElement>(null), air = useRef<HTMLParagraphElement>(null), card = useRef<HTMLButtonElement>(null);
  const game = useRef<Game | null>(null), sound = useRef<Sound | null>(null);
  const [readout, setReadout] = useState<Readout>({ state: "loading", gold: 0, leg: 0 });
  const [banner, setBanner] = useState({ text: "", n: 0 });
  const [said, setSaid] = useState("");
  const [soundOn, setSoundOn] = useState(readSound);
  // The best haul when the game opened (the first card's), and how each run ended against the best before it.
  const [best] = useState(readBest);
  const [ending, setEnding] = useState<{ record: number; beaten: boolean }>();
  const [calm] = useState(() => matchMedia("(prefers-reduced-motion: reduce)").matches);
  // On the way in until the stage opens: the dialog shows nothing of its own till then.
  const [arriving, setArriving] = useState(() => !calm && !!from?.current);
  const leaving = useRef(false), passage = useRef<AbortController | null>(null);

  // The game starts once its stage is in (the dialog's portal mounts it after this component), at the time of day it
  // was opened at.
  const open = useEffectEvent((stage: HTMLDivElement) => {
    const hearing = startSound();
    hearing.setOn(readSound());
    sound.current = hearing;
    let record = best, ended = false, ready: () => void = () => {};
    const shown = new Promise<void>((resolve) => { ready = resolve; });
    const strip = from?.current, away = !calm && !!strip;
    game.current = startGame(
      { stage, sky: sky.current!, world: world.current!, bar: bar.current!, air: air.current! },
      {
        time,
        calm,
        away,
        hear: hearing,
        show: (next) => {
          if (next.state !== "loading") ready();
          if (next.state === "over" && !ended) {
            const beaten = next.gold > record;
            setEnding({ record, beaten });
            if (beaten) {
              record = next.gold;
              keepBest(record);
            }
          }
          ended = next.state === "over";
          setReadout(next);
        },
        say: setSaid,
        flash: (text) => setBanner(({ n }) => ({ text, n: n + 1 })),
      },
    );
    const way = (passage.current = new AbortController());
    if (strip && away) {
      rowOut({
        strip, stage, ready: shown, hear: hearing, signal: way.signal,
        opening: () => { setArriving(false); game.current?.arrive(); },
      }).then(() => onShown?.(), () => {});
    } else onShown?.();
    return () => {
      way.abort();
      game.current?.stop();
      // However the game went, Rexie is back on the bowsprit.
      strip?.removeAttribute("data-rexie-away");
      hearing.close();
      game.current = sound.current = null;
    };
  });
  useEffect(() => (stage ? open(stage) : undefined), [stage]);

  // Focus goes into the card when there is one (after a run, once a held dive key can't press it), and onto the stage
  // while a run is on, so a key there is a dive, not a click.
  const { state } = readout;
  useEffect(() => {
    if (state === "playing") { stage?.focus({ preventScroll: true }); return; }
    const timer = window.setTimeout(() => card.current?.focus({ preventScroll: true }), state === "over" ? settle : 0);
    return () => window.clearTimeout(timer);
  }, [state, stage]);

  /** Back to Port: the game fades away; at once with reduced motion, or on the way in (nothing of it shows yet). */
  const leave = () => {
    if (leaving.current) return;
    leaving.current = true;
    const overlay = stage?.closest<HTMLElement>(".ui-modal-overlay");
    // Rexie is back on the bowsprit as the page comes back.
    from?.current?.removeAttribute("data-rexie-away");
    if (calm || arriving || !overlay) { passage.current?.abort(); onClose(); return; }
    void fadeAway(overlay).then(onClose);
  };

  const toggleSound = () => {
    const on = !soundOn;
    setSoundOn(on);
    keepSound(on);
    sound.current?.setOn(on);
  };
  const reached = readout.leg >= legs.length ? "Mission complete" : readout.leg ? `Made it to ${legs[readout.leg]}` : "Lost on the first leg";
  const begun = state === "playing" || state === "paused" || state === "over";

  return (
    <ModalDialog open onClose={leave} ariaLabelledBy={titleId} panelClassName="ahoy-panel" overlayClassName={arriving ? "ahoy-overlay ahoy-arriving" : "ahoy-overlay"}>
      <h2 id={titleId} className="sr-only">Rexie Ahoy</h2>
      <div ref={setStage} className="ahoy-stage" data-state={state} tabIndex={-1}>
        <canvas ref={sky} className="ahoy-sky" aria-hidden="true" />
        <canvas ref={world} className="ahoy-world" aria-hidden="true" />

        {/* A card over the stage: before a run, paused, and after it. First, so focus starts in it. */}
        {(state === "loading" || state === "ready" || state === "failed") && (
          <Card>
            <p className="ahoy-eyebrow">Off the Map</p>
            <p className="ahoy-title" aria-hidden="true">Rexie Ahoy</p>
            <p className="ahoy-story">Rexie has borrowed a rowing boat and sailed off the map. Bring him back with some gold.</p>
            <p className="ahoy-how">
              Hold <span className="ahoy-keys"><kbd>Space</kbd>, <kbd>↓</kbd> or </span>the screen to dive. Let go to rise to the
              surface and come up for air.
            </p>
            {state === "failed" ? <>
              <p className="ahoy-failed" role="alert">The sea couldn't be loaded. Check your connection, then open the game again.</p>
              <Button ref={card} type="button" variant="outline" onClick={leave}>Back to Port</Button>
            </> : <>
              <Button ref={card} type="button" disabled={state !== "ready"} onClick={() => game.current?.begin()}>Row Out</Button>
              <p className="ahoy-best" role="status">{state === "loading" ? "Readying the boat…" : best > 0 ? `Your best: ${best} gold.` : ""}</p>
            </>}
          </Card>
        )}
        {state === "paused" && (
          <Card>
            <h3 className="ahoy-title">Paused</h3>
            <Button ref={card} type="button" onClick={() => game.current?.resume()}>Carry On</Button>
          </Card>
        )}
        {state === "over" && readout.wreck && ending && (
          <Card>
            <h3 className="ahoy-title">{wrecks[readout.wreck]}</h3>
            <p>{reached}, with {readout.gold} gold.</p>
            {(ending.beaten || ending.record > 0) && (
              <p className="ahoy-best">
                {ending.beaten ? (ending.record ? `A new best (the last was ${ending.record}).` : "Your first haul.") : `Your best is ${ending.record}.`}
              </p>
            )}
            <div className="ahoy-actions">
              <Button ref={card} type="button" onClick={() => game.current?.begin()}>Row Again</Button>
              <Button type="button" variant="outline" onClick={leave}>Back to Port</Button>
            </div>
          </Card>
        )}

        {/* Across the top: the run's gold, where it is in the Mission and his air; sound, and the way back. */}
        <div ref={bar} className="ahoy-bar">
          <p className="ahoy-pill ahoy-gold" data-idle={!begun || undefined}><span className="sr-only">Gold: </span>{readout.gold}</p>
          <ol className="ahoy-course" aria-label="The Mission" data-idle={!begun || undefined}>
            {legs.map((leg, i) => (
              <li key={leg} className="ahoy-pill" data-on={i === readout.leg || undefined} data-done={i < readout.leg || undefined}>{leg}</li>
            ))}
          </ol>
          <div className="ahoy-controls">
            <p ref={air} className="ahoy-pill ahoy-air" aria-hidden="true" data-idle={!begun || undefined}><span /></p>
            <Button type="button" variant="outline" size="icon" aria-label="Sound" aria-pressed={soundOn} onClick={toggleSound}>
              {soundOn ? <Volume2 className="h-4 w-4" /> : <VolumeX className="h-4 w-4" />}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={leave}>Back to Port</Button>
          </div>
        </div>
        {banner.n > 0 && <p key={banner.n} className="ahoy-banner" aria-hidden="true">{banner.text}</p>}
      </div>
      <p className="sr-only" aria-live="polite">{said}</p>
    </ModalDialog>
  );
}
