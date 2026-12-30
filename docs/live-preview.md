# Live Preview

A run's live preview is its project's dev server, which Kingdom runs while you watch the work. Kingdom starts it when you ask, from `kingdom.yaml` in the run's folder, and reads that file again at every start, so the crew can write or change it as they build.

## kingdom.yaml

```yaml
preview:
  command: npm run dev -- --port "$PORT" --strictPort
  cwd: web
  env:
    NODE_ENV: development
  ready: /
  start_timeout: 60
  setup:
    command: npm ci
    inputs: [web/package-lock.json]
```

| Field | Meaning |
|---|---|
| `command` | Shell command that starts the dev server. It must listen on `$PORT` (`%PORT%` on Windows) on `localhost`. Required. |
| `cwd` | Folder to run the command in, inside the run's folder. Default: the run's folder. |
| `env` | Variables the command gets. Kingdom sets `PORT` itself, and the sandbox's own variables, such as `HOME` or `PATH`, can't be set. |
| `ready` | Path Kingdom requests until the server answers. Default: `/`. |
| `start_timeout` | Seconds the server has to answer, from 1 to 600. Default: 60. |
| `setup.command` | Shell command that installs the server's dependencies, such as `npm ci`. |
| `setup.inputs` | Files inside the run's folder, as paths from its top, such as lockfiles. Setup runs again when the command or one of these changes. Kingdom creates the folder a lockfile installs into next to it, `node_modules` for npm, pnpm, Yarn and Bun, `.venv` for uv, Poetry, PDM and Pipenv, because Linux and Windows let the install write only folders that exist. |
| `setup.timeout` | Seconds the install may take, up to 3600. Default: 600. |

The file must match Kingdom's schema exactly: an unknown field, `PORT` in `env`, or a `cwd` outside the run's folder keeps the preview from starting, and the reason is shown.

## What the Server May Do

The dev server runs in the same sandbox as the crew's shell commands, with these differences:

- It reads the project but writes only in generated folders, such as `node_modules`, `.venv`, `.next`, `.nuxt`, `.svelte-kit`, `.turbo` and `.parcel-cache`, at any depth. Kingdom creates the build caches before it starts, so it never changes your source files.
- It has no network access. Its `setup` reaches the package registries the run's builder may reach (with several building steps, only what all of them may reach), and also writes only generated folders.
- It serves only this computer. A server that listens on every address (`0.0.0.0`, `--host`) fails at once on macOS; bind it to `localhost`.
- On macOS its file watcher polls every 0.3 s, because the sandbox keeps FSEvents out of reach.

## In the Preview Pane

Once the run's folder holds `kingdom.yaml`, the run page's Preview pane offers the **Live App**, and opens on it unless you closed the pane for that run. **Start Preview** starts the server; while it installs or starts, the pane shows its output as it comes. Once it answers, the app runs in the pane with hot reload, and the toolbar has Back, Forward, Reload, the page's address, and Desktop, Tablet and Mobile widths. The **⋯** menu restarts, reinstalls or stops the server. A crashed server shows its reason and output, with **Restart** and **Reinstall**. A paused preview starts again when the pane shows it.

The builder, the reviewer and the validators open the same app in [their own browser](agent-browser.md), and their page calls count as viewing it.

## Its Address

You open a preview at its own address on `localhost`, which the run's Preview pane frames and **Open in New Tab** opens. Kingdom answers there and forwards each request, websockets for hot reload included, to the dev server on the port it gave it in `$PORT`. The address stays the same while Kingdom runs, across pauses, restarts and reinstalls, until a finished run's preview pauses: Kingdom then lets go of it, and the next start gets a new one.

Kingdom adds one script, `/__kingdom/preview-bridge.js`, to the server's HTML pages. It tells the Preview pane which page the app shows and steps the pane's Back and Forward through the app's own history; in a tab of its own it does nothing. The path is the preview's, so the app can't serve it. An app whose content security policy allows only its own scripts still runs it. One that allows only scripts with a nonce blocks it; the app works, but the pane shows only the path you typed and has no Back or Forward. WebKit, the engine behind Safari, refuses to step a framed page's history, so there the pane has no Back or Forward either.

## Setup

Before the server starts, Kingdom runs `setup` if it never succeeded for this run's folder, if its command or the contents of its inputs changed since, or when you ask it to reinstall; without a `setup`, reinstalling just restarts the preview. If the crew removes the installed packages themselves, reinstall. It waits for the crew's shell commands running in the folder to finish, and theirs wait for it, so neither sees the other's half-written packages. The preview shows **Installing** meanwhile, with the install's output. A failed install crashes the preview with its output, and the server doesn't start.

## Its Life

- **Starting** until the server answers at `ready`, then **Ready**. A server that does not answer within `start_timeout` is stopped.
- **Crashed** when it ends on its own. Its last output and the reason stay until it starts again or Kingdom restarts, also for a finished run, though a finished run's crashed preview no one views lets go of its address.
- **Paused** when no one has viewed it in the Preview pane or opened a page at its address for 10 minutes. Showing it in the pane, or opening or reloading a page at its address, starts it again. The app's own requests don't, such as a hot-reload client reconnecting, and neither do other websites, so a tab left open lets it pause; once the server runs again, that tab reloads itself. A finished run's preview that pauses is let go of; start it again from the run's Preview.
- **Stopped** when you stop it, or when its run ends if it started before. A finished run can still be previewed while its folder exists; that preview pauses once no one views it. A stopped or crashed preview's address shows a short page saying so; start it again from the run's Preview.

Kingdom records each server before it starts and closes the record only with proof that it stopped, so a preview never outlives Kingdom unnoticed and a run's folder is never removed under it.

## Frameworks

- **Vite**: `vite --port "$PORT" --strictPort`. Keep `--strictPort`: on macOS Kingdom holds the port on every address so the server can't be reached from the network, and Vite 8 reads that as taken, moves to the next port and is refused there.
- **Next.js 16.5**: `next dev -H localhost -p "$PORT"`. `next dev` writes `AGENTS.md` unless `next.config` sets `agentRules: false` and `experimental.agentUpgrade: false`, and it stops when it can't. On macOS, Turbopack needs `watchOptions: { pollIntervalMs: 300 }`, or use `next dev --webpack`.

On Windows, live previews are under construction: each start may get a new port, and see [Windows Shell Sandbox](windows-sandbox.md).
