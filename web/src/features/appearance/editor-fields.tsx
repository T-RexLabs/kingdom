import { useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { SelectField } from "@/components/ui/select-field";
import { selectedFill } from "@/components/ui/selection";
import { cn } from "@/lib/utils";
import { timeNames, times, type Time } from "@/theme/time-of-day";
import { AdvancedColors } from "./advanced-colors";
import {
  builtInThemes,
  canonicalRoleName,
  defaultTheme,
  type ResolvedThemeManifest,
  type RoleID,
  type ThemeManifest,
} from "@/theme";
import schemaText from "../../../../contracts/theme/theme.schema.json?raw";
import { ThemeImagePicker } from "./theme-image-picker";
import { useValidatedAssetURLs, type ValidatedAssetPreview } from "./use-theme-picker-assets";

const fontReferences: string[] =
  JSON.parse(schemaText).definitions.font.anyOf[0].enum;
const fontLabels: Record<string, string> = {
  "bundled:dm-sans": "DM Sans",
  "bundled:classic-sans": "Classic Windows (Tahoma)",
  "bundled:jetbrains-mono": "JetBrains Mono",
};
const ornamentationOptions = [
  { value: "minimal", label: "Minimal", description: "Plain surfaces, without artwork or decorative accents." },
  { value: "balanced", label: "Balanced", description: "The theme's full look: its paper, artwork, portraits and accent lines, standing still." },
  { value: "high", label: "High", description: "The full look with the theme's ornament set on its cards and under the page label, and gentle motion: pictures and pages fade in, buttons press and Rexie steps. Motion rests when reduced motion is on." },
  { value: "ludicrous", label: "Ludicrous Mode", description: "Everything in High, plus Kingdom's sea strip under every page header, with Rexie Ahoy a click away, a splash off the main buttons and bobbing sidebar icons. Motion rests when reduced motion is on." },
];
const ornamentSetOptions = [
  { value: "cord", label: "Ship's Cord" },
  { value: "gilt", label: "Gilt" },
  { value: "stars", label: "Stars" },
  { value: "circuit", label: "Circuit" },
  { value: "window", label: "Window" },
];
const roles = Object.keys(defaultTheme.identities) as RoleID[];
import {
  objectValue,
  stringAt,
  optionalStringAt,
  numberAt,
  setDraftField,
} from "./editor-values";
export function Field({
  label,
  help,
  children,
}: {
  label: string;
  help?: string;
  children: ReactNode;
}) {
  return (
    <label className="appearance-field">
      <span>{label}</span>
      {children}
      {help && <small className="appearance-help">{help}</small>}
    </label>
  );
}
// Keep a temporary empty value while editing instead of coercing it to zero.
// Only complete numbers enter the canonical draft; blur restores an empty field.
function NumericSetting({ label, value, min, max, help, change }: { label: string; value: number; min?: number; max?: number; help?: string; change: (value: number) => void }) {
  const [editing, setEditing] = useState<{ source: number; text: string } | null>(null);
  const text = editing?.source === value ? editing.text : String(value);
  return <Field label={label} help={help}>
    <input type="number" className="appearance-input" min={min} max={max} step="any" value={text}
      onChange={(event) => {
        const next = event.target.value;
        const numeric = Number(next);
        const complete = next !== "" && Number.isFinite(numeric);
        setEditing({ source: complete ? numeric : value, text: next });
        if (complete) change(numeric);
      }}
      onBlur={() => setEditing(null)} />
  </Field>;
}
export function EditorColors({
  manifest,
  resolved,
  disabled,
  time,
  setTime,
  change,
}: {
  manifest: ThemeManifest;
  resolved?: ResolvedThemeManifest;
  disabled: boolean;
  /** The time of day whose colors are being edited; the preview shows it too. */
  time: Time;
  setTime: (time: Time) => void;
  change: (next: ThemeManifest) => void;
}) {
  const base =
    builtInThemes.find(
      (theme) => theme.id === stringAt(manifest, "base", "id"),
    ) ?? defaultTheme;
  const view = resolved ?? base;
  const ornamentation = optionalStringAt(manifest, "surfaces", "ornamentation") ?? view.surfaces.ornamentation;
  const colors = view.times[time];
  const explicitTokens = Object.keys(objectValue(objectValue(objectValue(manifest.times)[time]).tokens)).length > 0;
  const update = (path: string[], value: unknown) =>
    change(setDraftField(manifest, path, value));
  return (
    <fieldset disabled={disabled} className="space-y-7">
      <section>
        <h3 id="theme-time-label" className="mb-2 text-sm font-medium">Time of Day</h3>
        <div role="group" aria-labelledby="theme-time-label" className="inline-flex gap-0.5 rounded-md border border-border bg-background p-1">
          {times.map((option) => (
            <Button key={option} type="button" variant="ghost" size="sm" aria-pressed={time === option} onClick={() => setTime(option)} className={cn(time === option && selectedFill)}>
              {timeNames[option]}
            </Button>
          ))}
        </div>
        <p className="appearance-help mt-2">Each time of day has its own colors. A time you don't change keeps the colors of the theme it's built on.</p>
      </section>
      <section>
        <h3 className="mb-4 text-sm font-medium">{timeNames[time]} Palette</h3>
        <div className="grid grid-cols-2 gap-4">
          {(["accent", "canvas", "surface", "text", "action", "ornament"] as const).map((key) => {
            const label = key[0].toUpperCase() + key.slice(1);
            // Action and Ornament are optional; until set, they show the color derived from the accent.
            const shown = optionalStringAt(manifest, "times", time, "palette", key) ?? colors.palette[key] ?? colors.tokens[key === "action" ? "action.background" : "ornament"];
            return (
              <Field key={key} label={label}>
                <div className="flex items-center gap-2">
                  <input
                    type="color"
                    aria-label={`${key} palette color picker`}
                    value={/^#[a-f0-9]{6}$/i.test(shown) ? shown : "#000000"}
                    onChange={(event) => update(["times", time, "palette", key], event.target.value)}
                    className="ui-color-field h-10 w-11 shrink-0 rounded border border-border bg-background p-1"
                  />
                  <input
                    className="appearance-input font-mono text-xs"
                    value={shown}
                    onChange={(event) => update(["times", time, "palette", key], event.target.value)}
                    aria-label={`${label} Palette Color`}
                  />
                </div>
              </Field>
            );
          })}
        </div>
        <p className="appearance-help mt-3">Action colors the main button and Ornament colors rings, rules, and selection marks. Without them, both follow the accent.</p>
        {(explicitTokens || !manifest.base) && (
          <div className="mt-4 rounded-lg border border-border p-4 text-xs text-foreground-muted">
            <p>
              Explicit semantic colors take priority over the palette.
              Regenerating removes these color overrides and uses the palette to
              derive the other colors.
            </p>
            <button
              type="button"
              className="appearance-link mt-2"
              onClick={() => {
                const next = structuredClone(manifest);
                next.base = next.base ?? {
                  id: defaultTheme.id as NonNullable<
                    ThemeManifest["base"]
                  >["id"],
                  version: defaultTheme.version,
                };
                delete next.times?.[time]?.tokens;
                change(next);
              }}
            >
              Use Palette Colors
            </button>
          </div>
        )}
      </section>
      <AdvancedColors manifest={manifest} resolved={view} time={time} change={change} />
      <section className="appearance-form-section">
        <h3>Typography</h3>
        <div className="grid gap-4 sm:grid-cols-2">
          {(["body", "display", "mono"] as const).map((slot) => (
            <SelectField
              key={slot}
              id={`theme-${slot}-font`}
              label={`${slot[0].toUpperCase() + slot.slice(1)} Font`}
              disabled={disabled}
                value={
                  optionalStringAt(manifest, "typography", slot) ??
                  view.typography[slot]
                }
                onChange={(next) =>
                  update(["typography", slot], next)
                }
              options={[
                ...fontReferences.map((font) => ({ value: font, label: fontLabels[font] ??
                      font
                        .slice(8)
                        .replaceAll("-", " ")
                        .replace(/\b\w/g, (char) => char.toUpperCase()) })),
                ...Object.entries(objectValue(manifest.assets))
                  .filter(
                    ([, asset]) =>
                      objectValue(asset).mediaType === "font/woff2",
                  )
                  .map(([id]) => ({ value: `asset:${id}`, label: `${id} (Local Font)` })),
              ]}
            />
          ))}
          <NumericSetting label="Heading Weight" min={1} max={1000} help="Use any CSS font weight from 1 to 1,000. The result depends on the font."
            value={numberAt(manifest, "typography", "headingWeight", view.typography.headingWeight)}
            change={(next) => update(["typography", "headingWeight"], next)} />
          <NumericSetting label="Body Weight" min={1} max={1000} help="Use any CSS font weight from 1 to 1,000. The result depends on the font."
            value={numberAt(manifest, "typography", "bodyWeight", view.typography.bodyWeight)}
            change={(next) => update(["typography", "bodyWeight"], next)} />
        </div>
      </section>
      <section className="appearance-form-section">
        <h3>Surfaces</h3>
        <div className="grid gap-4 sm:grid-cols-2">
          <SelectField id="theme-chrome" label="Control Style" disabled={disabled}
            value={optionalStringAt(manifest, "surfaces", "chrome") ?? view.surfaces.chrome ?? "flat"}
            onChange={(next) => update(["surfaces", "chrome"], next)}
            options={[{ value: "flat", label: "Modern" }, { value: "classic", label: "Classic Desktop" }]} />
          <SelectField id="theme-icon-rendering" label="Icon Colors" disabled={disabled}
            value={optionalStringAt(manifest, "surfaces", "iconRendering") ?? view.surfaces.iconRendering ?? "mask"}
            onChange={(next) => update(["surfaces", "iconRendering"], next)}
            options={[{ value: "mask", label: "Match Text" }, { value: "original", label: "Original Artwork" }]} />
          <SelectField id="theme-button-shape" label="Button Shape" disabled={disabled}
            value={optionalStringAt(manifest, "surfaces", "buttonShape") ?? view.surfaces.buttonShape ?? "rounded"}
            onChange={(next) => update(["surfaces", "buttonShape"], next)}
            options={[{ value: "square", label: "Square" }, { value: "rounded", label: "Rounded" }, { value: "pill", label: "Pill" }]} />
          <NumericSetting label="Corner Radius" min={0} help="Pixels, for cards, panels, fields, and Rounded buttons. Use 0 for square corners; decimal values are welcome."
            value={numberAt(manifest, "surfaces", "radius", view.surfaces.radius)}
            change={(next) => update(["surfaces", "radius"], next)} />
          <NumericSetting label="Border Width" min={0} help="Pixels. Use 0 for no border; decimal values are welcome."
            value={numberAt(manifest, "surfaces", "borderWidth", view.surfaces.borderWidth)}
            change={(next) => update(["surfaces", "borderWidth"], next)} />
          <SelectField id="theme-elevation" label="Elevation" disabled={disabled}
              value={
                optionalStringAt(manifest, "surfaces", "elevation") ??
                view.surfaces.elevation
              }
              onChange={(next) =>
                update(["surfaces", "elevation"], next)
              }
              options={[{ value: "flat", label: "Flat" }, { value: "soft", label: "Soft" }]}
          />
          <div className="space-y-2">
            <SelectField id="theme-ornamentation" label="Ornamentation" disabled={disabled}
              value={ornamentation}
              onChange={(next) => update(["surfaces", "ornamentation"], next)}
              options={ornamentationOptions}
            />
            <p className="appearance-help">{ornamentationOptions.find((option) => option.value === ornamentation)?.description}</p>
            {ornamentation === "ludicrous" && <p className="appearance-help">Tiny arms. Absolutely no restraint.</p>}
          </div>
          <div className="space-y-2">
            <SelectField id="theme-ornament-set" label="Ornament Set" disabled={disabled}
              value={optionalStringAt(manifest, "surfaces", "ornamentSet") ?? view.surfaces.ornamentSet}
              onChange={(next) => update(["surfaces", "ornamentSet"], next)}
              options={ornamentSetOptions}
            />
            <p className="appearance-help">Drawn on cards and under the page label at High and in Ludicrous Mode, in the theme's own colors.</p>
          </div>
          <div className="space-y-2 sm:col-span-2">
          <SelectField id="theme-color-scheme" label="Native Control Scheme" disabled={disabled}
              value={
                optionalStringAt(manifest, "times", time, "colorScheme") ?? colors.colorScheme
              }
              onChange={(next) => update(["times", time, "colorScheme"], next)}
              options={[{ value: "dark", label: "Dark" }, { value: "light", label: "Light" }]}
          />
          <p className="appearance-help">Changes browser-drawn controls, such as checkboxes and date pickers. The palette stays the same.</p>
          </div>
        </div>
      </section>
    </fieldset>
  );
}
export function EditorIdentity({
  manifest,
  resolved,
  assetPreview,
  disabled,
  role,
  setRole,
  change,
}: {
  manifest: ThemeManifest;
  resolved?: ResolvedThemeManifest;
  assetPreview?: ValidatedAssetPreview;
  disabled: boolean;
  role: RoleID;
  setRole: (role: RoleID) => void;
  change: (next: ThemeManifest) => void;
}) {
  const base =
    builtInThemes.find(
      (theme) => theme.id === stringAt(manifest, "base", "id"),
    ) ?? defaultTheme;
  const view = resolved ?? base;
  const identity = view.identities[role];
  const update = (path: string[], value: unknown) =>
    change(setDraftField(manifest, path, value));
  const assetTheme = assetPreview?.manifest ?? view;
  const assetURLs = useValidatedAssetURLs(assetTheme, assetPreview);
  return (
    <fieldset disabled={disabled} className="space-y-4">
      <SelectField id="theme-responsibility" label="Responsibility" disabled={disabled}
          value={role}
          onChange={(next) => setRole(next as RoleID)}
          options={roles.map((id) => ({ value: id, label: canonicalRoleName(id) }))}
      />
      <p className="appearance-help">
        The canonical responsibility stays visible. Names and lore change
        presentation; permissions, actions and generated replies stay the same.
      </p>
      <Field label="Display Name">
        <input
          className="appearance-input"
          maxLength={80}
          value={
            optionalStringAt(manifest, "identities", role, "name") ??
            identity.name
          }
          onChange={(event) =>
            update(["identities", role, "name"], event.target.value)
          }
        />
      </Field>
      <Field label="Lore">
        <textarea
          className="appearance-input min-h-32"
          value={
            optionalStringAt(manifest, "identities", role, "lore") ??
            identity.lore ??
            ""
          }
          onChange={(event) =>
            update(["identities", role, "lore"], event.target.value)
          }
        />
      </Field>
      <ThemeImagePicker
        id="theme-role-icon" label="Role Icon" kind="icon" disabled={disabled}
        theme={assetTheme} assetURLs={assetURLs}
        value={optionalStringAt(manifest, "icons", `role.${role}`) ?? view.icons[`role.${role}`]}
        onChange={(next) => update(["icons", `role.${role}`], next)}
      />
      <ThemeImagePicker id="theme-portrait" label="Portrait" help="An optional avatar for this role, shown in its agent details. Choose an uploaded image; the role icon is used separately in navigation and activity." kind="image" disabled={disabled}
          theme={assetTheme} assetURLs={assetURLs}
          value={stringAt(manifest, "identities", role, "portrait")}
          inheritedValue={base.identities[role].portrait}
          onChange={(next) =>
            update(
              ["identities", role, "portrait"],
              next || undefined,
            )
          }
      />
      <details className="appearance-form-section">
        <summary className="text-sm">Navigation and Workflow Icons</summary>
        <div className="mt-4 grid gap-4 sm:grid-cols-2">
          {Object.keys(defaultTheme.icons)
            .filter((key) => !key.startsWith("role."))
            .map((key) => (
              <ThemeImagePicker
                key={key}
                id={`theme-icon-${key}`} kind="icon" disabled={disabled}
                theme={assetTheme} assetURLs={assetURLs}
                label={key
                  .replaceAll(".", " · ")
                  .replaceAll("-", " ")
                  .replace(/\b\w/g, (char) => char.toUpperCase())}
                value={optionalStringAt(manifest, "icons", key) ?? stringAt(view, "icons", key)}
                onChange={(next) => update(["icons", key], next)}
              />
            ))}
        </div>
      </details>
      <details className="appearance-form-section">
        <summary className="text-sm">App Wording</summary>
        <p className="appearance-help mt-3">
          Customize the headings, welcome messages, and work order names shown
          throughout the App.
        </p>
        <div className="mt-4 space-y-4">
          {Object.keys(defaultTheme.copy).map((key) => (
            <Field
              key={key}
              label={key
                .replaceAll(".", " · ")
                .replace(/([A-Z])/g, " $1")
                .replace(/\b\w/g, (char) => char.toUpperCase())}
            >
              <textarea
                className="appearance-input"
                value={
                  optionalStringAt(manifest, "copy", key) ??
                  stringAt(view, "copy", key)
                }
                onChange={(event) => update(["copy", key], event.target.value)}
              />
            </Field>
          ))}
        </div>
      </details>
      <details className="appearance-form-section">
        <summary className="text-sm">Artwork</summary>
        <p className="appearance-help mt-3">Optional illustrations for specific areas of the app. Upload an image under Local Assets, then choose where it appears. Artwork and portraits are hidden at Minimal ornamentation.</p>
        <div className="mt-4 space-y-4">
          {["overview", "planningEmpty", "agentBackdrop", "paper", "washSplash", "washCloud", "washStreak", "washStroke", "empty", "divider"].map((key) => (
            <ThemeImagePicker
              key={key}
              id={`theme-artwork-${key}`}
              kind="image" theme={assetTheme} assetURLs={assetURLs}
              label={key
                .replace(/([A-Z])/g, " $1")
                .replace(/\b\w/g, (char) => char.toUpperCase())}
              help={{ overview: "A picture below the Overview title, always shown whole.", planningEmpty: "A whole picture with an empty middle. The planning welcome is written inside it on wide screens.", agentBackdrop: "A banner above each role card on the Agents page. Text stays outside the image.", paper: "A seamless texture around mid grey, blended softly over pages, cards, and panels. It is drawn at half its pixel size.", washSplash: "A small round splash of paint, behind the eyebrow of some page titles. Leave the background transparent.", washCloud: "A broad cloud of paint, behind the whole title of some pages.", washStreak: "A short thin streak of paint, behind the eyebrow of some page titles.", washStroke: "A long brush stroke, behind the title and description of some pages.", empty: "A small picture shown in empty lists and pages.", divider: "A line drawing between sections, about 324 by 28. Only its shape is used, in the accent color." }[key]}
              disabled={disabled}
                value={stringAt(manifest, "artwork", key)}
                inheritedValue={stringAt(base, "artwork", key)}
                onChange={(next) =>
                  update(["artwork", key], next || undefined)
                }
            />
          ))}
        </div>
      </details>
    </fieldset>
  );
}

export function EditorAgentVoice({
  manifest,
  disabled,
  change,
}: {
  manifest: ThemeManifest;
  disabled: boolean;
  change: (next: ThemeManifest) => void;
}) {
  return (
    <fieldset disabled={disabled} className="max-w-3xl space-y-5">
      <div>
        <h2 className="text-base font-medium">Communication Style</h2>
        <p className="appearance-help mt-2">
          Describe how agents should communicate when this style is selected on
          the Agents page. Keep this to tone and wording; Kingdom still controls
          each role’s responsibilities and required output.
        </p>
      </div>
      <Field
        label="Style Guidance"
        help="This text is included as communication-style guidance. It is not applied until selected as the workspace style or a role override on the Agents page."
      >
        <textarea
          className="appearance-input min-h-40"
          maxLength={2000}
          value={manifest.agentVoice ?? ""}
          placeholder="Use calm, concise nautical language. Address the team as a crew and use sailing metaphors sparingly."
          onChange={(event) =>
            change(
              setDraftField(
                manifest,
                ["agentVoice"],
                event.target.value || undefined,
              ),
            )
          }
        />
      </Field>
    </fieldset>
  );
}
