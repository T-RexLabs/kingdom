import { useCallback, useState, type CSSProperties, type ReactNode } from "react";
import { artworkURL, cssURL } from "./assets";
import { useRoleIdentity, useTheme, useThemeCopy } from "./context";
import type { ArtworkSlot, CopySlot } from "./contract";
import { ThemeIcon } from "./theme-icon";

// Each piece of theme art has a view, which takes its image URL and works for any manifest (the app or a preview),
// and a component, which reads the active theme.

export function ThemeCopy({ slot }: { slot: CopySlot }) { return <>{useThemeCopy(slot)}</>; }
export function RoleIdentity({ role, showResponsibility = true, className = "" }: { role: string; showResponsibility?: boolean; className?: string }) {
  const identity = useRoleIdentity(role);
  return <span className={`theme-role-identity ${className}`}><RoleAvatar role={role} size={28} /><span><span className="theme-role-name">{identity.name}</span>{showResponsibility && identity.name !== identity.canonicalName && <span className="theme-role-responsibility">{identity.canonicalName}</span>}</span></span>;
}

/** How a picture came: `ready` when the browser already had it, `waiting` while it loads, then `arrived`. At High and
 * above, motion.css fades a waiting picture in once it arrives, the way the homepage does; a ready one shows at once. */
type Arrival = "waiting" | "arrived" | "ready";

/** An image that gives way to `fallback` (or nothing) if it can't be loaded. */
function OptionalImage({ src, alt, className, fallback = null }: { src: string; alt: string; className?: string; fallback?: ReactNode }) {
  const [failed, setFailed] = useState(false);
  const [arrival, setArrival] = useState<Arrival>("waiting");
  // Runs before the first paint: a picture the browser already holds is complete by then.
  const seeIfReady = useCallback((image: HTMLImageElement | null) => { if (image?.complete && image.naturalWidth > 0) setArrival((now) => now === "waiting" ? "ready" : now); }, []);
  return failed ? fallback : <img ref={seeIfReady} src={src} alt={alt} className={className} data-arrival={arrival}
    onLoad={() => setArrival((now) => now === "waiting" ? "arrived" : now)} onError={() => setFailed(true)} />;
}

export function ThemeArtwork({ slot, alt = "", className, fallback = null }: { slot: ArtworkSlot; alt?: string; className?: string; fallback?: ReactNode }) {
  const { theme, assetURLs } = useTheme();
  const src = artworkURL(theme, assetURLs, theme.artwork[slot]);
  return src ? <OptionalImage key={src} src={src} alt={alt} className={className} fallback={fallback} /> : fallback;
}

/** A role's face: its portrait in a ring, or its icon when there is no portrait or it can't be loaded. Decorative
 * unless given `alt`. Small portraits crop closer, so a face still reads at chat and diagram sizes. */
export function RoleAvatarView({ role, size, portrait, icon, alt = "", className = "" }: { role: string; size: number; portrait?: string; icon: ReactNode; alt?: string; className?: string }) {
  return <span
    className={`theme-role-avatar ${className}`}
    data-role-avatar={role}
    data-portrait={portrait ? (size < 64 ? "close" : "full") : undefined}
    style={{ "--role-avatar-size": `${size}px` } as CSSProperties}
    aria-hidden={alt ? undefined : true}
  >
    {portrait ? <OptionalImage key={portrait} src={portrait} alt={alt} fallback={icon} /> : icon}
  </span>;
}
export function RoleAvatar({ role, size, className }: { role: string; size: number; className?: string }) {
  const { theme, assetURLs } = useTheme();
  const identity = useRoleIdentity(role);
  return <RoleAvatarView role={role} size={size} className={className} portrait={artworkURL(theme, assetURLs, identity.portrait)} icon={<ThemeIcon slot={`role.${role}`} size={Math.round(size * 0.5)} />} />;
}

/** Words written inside a whole picture, the way the homepage letters its page titles onto the chart table: the
 * picture keeps its own proportions and the words sit in its clear middle; on narrow screens they move below it. With
 * no picture (or at minimal), just the words. */
export function ThemeScene({ slot, children }: { slot: ArtworkSlot; children: ReactNode }) {
  const { theme, assetURLs } = useTheme();
  const src = artworkURL(theme, assetURLs, theme.artwork[slot]);
  if (!src) return <div className="space-y-4">{children}</div>;
  return <div className="theme-scene">
    <OptionalImage key={src} src={src} alt="" className="theme-scene-picture" />
    <div className="theme-scene-words">{children}</div>
  </div>;
}

/** The shapes of paint a theme can lay behind page titles (artwork `washSplash`, `washCloud`, `washStreak`,
 * `washStroke`). Each shape has its own size and place, taken from the homepage. */
export type WashShape = "splash" | "cloud" | "streak" | "stroke";
const washSlots = { splash: "washSplash", cloud: "washCloud", streak: "washStreak", stroke: "washStroke" } as const satisfies Record<WashShape, ArtworkSlot>;
export function TitleWashView({ shape, src }: { shape: WashShape; src?: string }) {
  return src ? <span className="ui-title-wash" data-wash={shape} aria-hidden="true"><OptionalImage key={src} src={src} alt="" /></span> : null;
}
export function TitleWash({ shape }: { shape: WashShape }) {
  const { theme, assetURLs } = useTheme();
  return <TitleWashView shape={shape} src={artworkURL(theme, assetURLs, theme.artwork[washSlots[shape]])} />;
}

/** Between two sections: the theme's divider drawing in the accent, centred, as the homepage separates its sections;
 * a plain rule when the theme has none (or is minimal). */
export function SectionDivider() {
  const { theme, assetURLs } = useTheme();
  const src = artworkURL(theme, assetURLs, theme.artwork.divider);
  if (!src) return <hr className="ui-section-rule" />;
  return <div className="ui-section-divider" aria-hidden="true"><span style={{ maskImage: cssURL(src) }} /></div>;
}
