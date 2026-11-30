import { useState, type CSSProperties, type ReactNode } from "react";
import { imageAssetURL } from "./assets";
import { useRoleIdentity, useTheme, useThemeCopy } from "./context";
import { showsArtwork, type ArtworkSlot, type CopySlot } from "./contract";
import { ThemeIcon } from "./theme-icon";

export function ThemeCopy({ slot }: { slot: CopySlot }) { return <>{useThemeCopy(slot)}</>; }
export function RoleIdentity({ role, showResponsibility = true, className = "" }: { role: string; showResponsibility?: boolean; className?: string }) {
  const identity = useRoleIdentity(role);
  return <span className={`theme-role-identity ${className}`}><RoleAvatar role={role} size={28} /><span><span className="theme-role-name">{identity.name}</span>{showResponsibility && identity.name !== identity.canonicalName && <span className="theme-role-responsibility">{identity.canonicalName}</span>}</span></span>;
}
function OptionalImage({ src, alt, className, fallback = null }: { src: string; alt: string; className?: string; fallback?: ReactNode }) {
  const [failed, setFailed] = useState(false);
  return failed ? fallback : <img src={src} alt={alt} className={className} onError={() => setFailed(true)} />;
}
export function ThemeArtwork({ slot, alt = "", className }: { slot: ArtworkSlot; alt?: string; className?: string }) {
  const { theme, assetURLs } = useTheme();
  const src = showsArtwork(theme) ? imageAssetURL(theme, assetURLs, theme.artwork[slot]) : undefined;
  return src ? <OptionalImage key={src} src={src} alt={alt} className={className} /> : null;
}

/** A role's face wherever it appears: its portrait in a ring, or its icon when the theme has no portrait (or is minimal). */
export function RoleAvatar({ role, size, className = "" }: { role: string; size: number; className?: string }) {
  const { theme, assetURLs } = useTheme();
  const identity = useRoleIdentity(role);
  const src = showsArtwork(theme) ? imageAssetURL(theme, assetURLs, identity.portrait) : undefined;
  const style = { "--role-avatar-size": `${size}px` } as CSSProperties;
  const icon = <span className={`theme-role-avatar ${className}`} data-role-avatar={role} style={style} aria-hidden="true"><ThemeIcon slot={`role.${role}`} size={Math.round(size * 0.5)} /></span>;
  if (!src) return icon;
  // Small portraits crop closer, so a face still reads at chat and diagram sizes.
  return <span className={`theme-role-avatar ${className}`} data-role-avatar={role} data-portrait={size < 64 ? "close" : "full"} style={style} aria-hidden="true">
    <OptionalImage key={src} src={src} alt="" fallback={<ThemeIcon slot={`role.${role}`} size={Math.round(size * 0.5)} />} />
  </span>;
}

/** Words written inside a whole picture, the way the homepage letters its page titles onto the chart table: the
 * picture keeps its own proportions and the words sit in its clear middle; on narrow screens they move below it. With
 * no picture (or at minimal), just the words. */
export function ThemeScene({ slot, children }: { slot: ArtworkSlot; children: ReactNode }) {
  const { theme, assetURLs } = useTheme();
  const src = showsArtwork(theme) ? imageAssetURL(theme, assetURLs, theme.artwork[slot]) : undefined;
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
export function TitleWash({ shape }: { shape: WashShape }) {
  const { theme, assetURLs } = useTheme();
  const src = showsArtwork(theme) ? imageAssetURL(theme, assetURLs, theme.artwork[washSlots[shape]]) : undefined;
  return src ? <span className="ui-title-wash" data-wash={shape} aria-hidden="true"><OptionalImage key={src} src={src} alt="" /></span> : null;
}

/** Between two sections: the theme's divider drawing in the accent, centred, as the homepage separates its sections;
 * a plain rule when the theme has none (or is minimal). */
export function SectionDivider() {
  const { theme, assetURLs } = useTheme();
  const src = showsArtwork(theme) ? imageAssetURL(theme, assetURLs, theme.artwork.divider) : undefined;
  if (!src) return <hr className="ui-section-rule" />;
  return <div className="ui-section-divider" aria-hidden="true"><span style={{ maskImage: `url("${src.replaceAll('"', "%22")}")` }} /></div>;
}
