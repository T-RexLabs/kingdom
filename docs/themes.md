# Themes and Appearance

Appearance lets you choose how Kingdom looks. A theme can change colors, fonts, icons, artwork, and some descriptive text. A theme may also define an optional communication style for agents, but it cannot change what a role is allowed to do, what a status means, or provider settings.

Kingdom includes five themes: Obsidian Court, Nautilus, Astral Council, Software Lab, and Workstation 98. Nautilus is the default.

## Choose a Theme

Open **Appearance** and choose a theme. Your choice is saved in this browser for this Kingdom workspace. Publishing a theme makes it available to people using the workspace; it does not select it for them.

If a selected revision is no longer available, Kingdom uses Nautilus and shows a message. Your saved choice is kept so you can restore it if the revision becomes available again.

## Create and Preview

Choose **Create Theme** to start from a bundled theme. The visual controls and the theme file editor change the same draft.

Choose **Preview in App** to try the draft while you move through Kingdom. Preview is private and temporary. It does not save shared files or change your selected theme. You can restore your previous appearance from the preview banner.

The editor keeps its draft while you navigate and after reloading the same tab, when session storage is available. Download a copy if you need to keep your work before clearing browser data or closing the tab.

## Save and Publish

**Save Source** writes editable theme files to the workspace. **Publish Revision** makes the saved version available in Appearance. **Use This Revision** selects it for your browser. These are separate steps, so publishing does not change anyone's selection.

A published theme ID and version belong to that exact presentation. To publish different content under the same ID, use a new version. You can also make a copy with a new ID.

If saving or publishing reports an uncertain result, keep your draft and use the recovery option in Kingdom. A theme looking current does not prove that a previous save or publish finished.

## Edit Theme Files

The [theme schema](../contracts/theme/theme.schema.json) defines the supported fields. Start with the [Harbor Workshop example](../contracts/theme/fixtures/harbor-workshop.json) or a file under [`contracts/theme/builtin/`](../contracts/theme/builtin/).

Editable sources live at `.kingdom/themes/<id>/theme.json`. Put declared assets under that theme's `assets/` folder. The folder name and the manifest ID must match. You may build on one exact bundled version or provide a complete theme. Longer chains of themes are not supported.

In **Appearance**, choose **Refresh** to discover themes you added in files. Discovery does not publish them. Open the source in **Create Theme**, check any validation messages, preview it, then save and publish it when ready. Invalid edits stay available in the editor, and they do not replace a revision that is already published.

For an automated editor, use Kingdom's authenticated source API and pass the `expected_source_digest` returned when reading the source. Direct file edits do not take part in the API's shared write lock. Avoid editing a file while Kingdom is saving or publishing it; a digest conflict means the source changed and should be read again before continuing.

## What a Theme Can Change

Themes can set semantic colors, typography, surfaces, icons, artwork, role names, lore, portraits, and a small set of fixed interface text. Role names can change, but canonical role IDs and responsibilities remain the same: Kingdom describes each role's job itself, in the same words everywhere. To change how a role works, use its Agent Guidance on the Agents page.

Theme text is plain text. An optional Communication Style describes phrasing and tone only. It does not change agent responsibilities, Kingdom rules, evidence requirements, or output formats, and it has no effect until an operator selects that exact theme revision on the Agents page. Kingdom copies the resolved style into shared agent settings, so editing or unpublishing a theme does not change an already selected style. Visual theme selection remains local to each browser; agent communication settings are shared workspace state and affect only runs or planning sessions created after the change. Themes cannot provide HTML, Markdown, CSS, scripts, or provider settings. Assets must be declared in the package and served by Kingdom. Remote assets, links, and undeclared files are rejected. See the [theme package guide](../contracts/theme/README.md) for supported asset formats, safety checks, and size limits.

Artwork has fixed places in the app:

* **Overview**: a picture below the Overview title, always shown whole.
* **Planning Empty**: a picture with an empty middle. On wide screens Kingdom writes the planning welcome inside it.
* **Agent Backdrop**: the band at the top of each agent card.
* **Paper**: a tileable texture laid over the page, cards, and panels.
* **Washes**: four shapes of paint behind page titles: a small **Splash** and a short **Streak** behind the eyebrow, a broad **Cloud** behind the whole title, and a long **Stroke** behind the title and description. Each page uses one shape, so the washes vary across Kingdom.
* **Divider**: a line drawing between sections, colored with the accent.
* **Empty**: the picture in empty lists and pages.

A role can also have a **Portrait**, shown wherever that role appears. Without one, Kingdom shows the role's icon.

Every theme has colors for three times of day: **day**, **dusk**, and **night**. Kingdom follows your clock: dusk from 5 to 7 and from 18 to 21, night from 21 to 5, and day otherwise. The sun and moon at the right end of each page's header shows the time on screen and steps through following the clock, day, dusk, and night; a time you pick stays until you pick again, in this browser. Changing time fades the whole page to the new colors, in every theme. Each built-in theme is light by day and dark at night. A theme built on another keeps that theme's colors for any time it doesn't change, which is how the editor works. A standalone theme file that leaves a time out looks the same as its day.

Each time has its own palette: four colors (canvas, surface, text, and accent) and two optional ones. **Action** colors the main button on each page. **Ornament** colors portrait rings, rules, and the marks on whatever is selected, such as the current tab, and warms raised and selected fills toward itself. Without them, both follow the accent. Kingdom derives every other color of that time from its palette, so changing one palette color keeps the rest of that time consistent and leaves the other times as they are. The brand icon is always drawn as a shape in the accent, so it reads at every time of day. `surfaces.buttonShape` makes buttons `square`, `rounded` (the default, following the theme's corner radius), or `pill`. Square and pill buttons keep their shape whatever the corner radius of cards and panels.

The `surfaces.ornamentation` setting accepts `minimal`, `balanced`, `high`, or `ludicrous`. **Minimal** keeps the interface flat: it shows no artwork, and roles show their icons instead of portraits. The other levels show the theme's artwork and portraits. **High**, the built-in themes' level, adds the theme's ornament set, drawn on its cards' corners and under the page label, and the homepage's small motion: pictures fade in as they load, a page fades in as it opens, a button sinks as it's pressed (classic chrome keeps its own pressed bevel), Rexie steps in place while you hover the brand, and on a run's diagram the portrait of the role working now rocks gently. **Ludicrous Mode** keeps all of that and adds Kingdom's sea strip under every page header: the homepage's ship riding a calm sea with Rexie on the bowsprit, spray at the bow and gulls overhead, under the homepage's sky for the time of day. The strip is the same in every theme. Pressing it opens Rexie Ahoy, the homepage's game: Rexie rows across a cross-section of the sea through the five legs of a Mission, diving under hazards at the surface and rising over those below, while the weather and the hour change around him. It has sound, off until turned on in the game and remembered in that browser, as is the best haul. Its code, art and sound load only when it's opened; typing "ahoy" anywhere outside a field opens it too. Rexie's pose follows the Missions: surprised and hopping while one waits for your decision, proud for a minute after one succeeds, at his spyglass while any run, and otherwise fishing (dozing at night). Now and then a message in a bottle drifts by in the strip; opened, it holds a line about the workspace's own Missions. The main button splashes on hover like the homepage's sea, and sidebar icons bob. Reduced motion stops anything that moves while keeping the decoration visible; fades aren't motion, so they stay.

`surfaces.ornamentSet` picks which of Kingdom's ornament sets High and Ludicrous draw: `cord` (Nautilus's Ship's Cord, in the ship's own colors), `gilt` (Obsidian Court), `stars` (Astral Council), `circuit` (Software Lab), or `window` (Workstation 98's title bar and progress bar). Every set but the cord is drawn in the theme's ornament color. A theme built on another keeps its base's set unless it picks its own.

## Export and Remove

**Export** downloads a package with `theme.json` and its declared assets. **Import Package** validates and publishes the package. It does not replace editable source or select the imported theme for you.

**Unpublish** removes a custom theme from the available catalog. Its editable files and published history remain. **Delete Source** removes the editable files as a separate action; published revisions remain saved. Bundled themes cannot be edited or unpublished, but you can create a copy.

For implementation details about validation, asset limits, revision identity, and storage, see the [theme package guide](../contracts/theme/README.md). For shared interface components, see the [presentation layer guide](../web/src/theme/README.md).
