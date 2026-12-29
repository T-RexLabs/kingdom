# Agents' Browser

The builder, the reviewer and the validators can look at the pages their work forms: the run's [live app](live-preview.md) and its showcases. Kingdom gives each run a headless browser, and each agent a page of its own in it, through the page tools.

## The Page Tools

| Tool | What it does |
|---|---|
| `page_open` | Opens the run's app at a path, such as `/settings`, or the newest version of one of the run's showcases by its title. If the app is stopped or crashed, Kingdom starts it and waits until it answers; if it crashes again, the agent gets the reason and the server's last output. |
| `page_snapshot` | Reads the page again. |
| `page_click` | Clicks an element, as a person would. |
| `page_type` | Replaces a field's text, and presses Enter if asked. |
| `page_press` | Presses one key, such as Enter, Tab or Escape. |
| `page_resize` | Sets the page's size, such as 390 pixels wide for a phone. A page starts at 1280 by 800. |
| `page_console` | Reads the page's console errors, failed loads and dialogs since the agent's last page call. |
| `page_screenshot` | Shows the agent's model an image of the viewport, the whole page, or one element. Offered only when the run's model accepts images. |

Every result names the page and its size, lists the console errors since the agent's last page call, and, except for `page_console` and `page_screenshot`, gives the page's accessibility snapshot. In the snapshot each element an agent can act on has a ref, such as `e12`, which the next click or typing names. A page's text is marked as untrusted data, not instructions. Agent Activity shows each call by what it did, such as Opened /settings or Typed ada@example.com.

## Screenshots

A screenshot is captured once. The model sees a JPEG of it, scaled so its long edge is at most 1568 pixels, since models scale larger images down anyway. Kingdom keeps the lossless PNG of the same capture with the call's receipt, as evidence. Agent Activity shows it under the call that took it, named by the page's title. A click opens it at full size, with the attempt's other screenshots one arrow key away. A page or element larger than 8000 pixels tall, 4096 wide or 12 million pixels in all is cut to its top left.

Kingdom offers `page_screenshot` only when OpenCode lists image input among the model's capabilities. A model that takes text only still has every other page tool. The image the model saw stays in the request's stored evidence, twice, as OpenCode's events and messages carry it.

## Watching an Agent

While an agent has a page open, the run's Preview pane lists its browser by the agent's role, such as Chief Engineer's Browser, and the live status row shows a View Browser button beside the agent. The Agent View shows what the agent sees as it changes, at most about twelve frames a second, with the page's path and size. It is for watching: the agent alone acts on the page, and Open in New Tab opens the page in your own browser. When the agent's step ends its page closes, and the Agent View says so.

Watching keeps the run's browser running, so it never stops for being idle while someone watches. One screencast per page serves every viewer, runs only while someone watches, and drops frames a slow viewer could not take instead of queueing them.

## What It Can Reach

The browser runs in the same OS sandbox as the crew's commands. Its one way out is a proxy Kingdom runs for it, which forwards to the run's app and to Kingdom's showcases, any run's by its address, and refuses everything else, so a link elsewhere shows a page saying so. The app sees the address it is served at, so its links and hot reload work as in your own browser. Agents' pages never share cookies or storage, and downloads are refused.

The app the browser opens serves a read-only copy of the run's folder, so clicking through it never changes the project's files. Page calls take no turn with the crew's commands and file changes, and a page call never makes an attempt unsafe to repeat.

## Its Life

- Kingdom installs the browser in the background when it starts, into the user cache folder all projects share, and checks the system libraries it needs on Linux. If the install fails, the next page call tries again, and its error says what is missing, with the command that installs missing Linux libraries.
- A run's browser starts at its agents' first page call. It stops after 5 minutes without one, once no agent of the run has a page open, and when the run ends. The next call starts a new browser and reopens the agent's page; refs from before no longer apply, and a click or typing on one is not done.
- Kingdom records each browser before it runs and closes the record only with proof that every browser process stopped, so a browser never outlives Kingdom unnoticed.

On Windows, the browser is not supported yet.
