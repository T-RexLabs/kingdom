# Agents' Browser

The plan author, the builder, the reviewer and the validators can look at the pages their work forms, the run's [live app](live-preview.md) and its showcases, and at the web as the run's [Internet Access](config-reference.md#internet-access-and-allowed-hosts) allows. The planner chat can look at any run's, and at the web as the chat's own Internet Access allows. Kingdom gives each run a headless browser, and each planning session one for its web pages; each agent, and each planner turn, has a page of its own, through the page tools.

## The Page Tools

| Tool | What it does |
|---|---|
| `page_open` | Opens the run's app at a path, such as `/settings`, the newest version of one of the run's showcases by its title, or a web address. If the app is stopped or crashed, Kingdom starts it and waits until it answers; if it crashes again, the agent gets the reason and the server's last output. The planner opens only web addresses with it, and a run's page with `run_open`. |
| `page_snapshot` | Reads the page again. |
| `page_read` | Reads the page as text: its main content as a person reads it, then its links. For a long page, such as documentation. |
| `page_click` | Clicks an element, as a person would. |
| `page_type` | Replaces a field's text, and presses Enter if asked. |
| `page_press` | Presses one key, such as Enter, Tab or Escape. |
| `page_resize` | Sets the page's size, such as 390 pixels wide for a phone. A page starts at 1280 by 800. |
| `page_console` | Reads the page's console errors, failed loads and dialogs since the agent's last page call. |
| `page_screenshot` | Shows the agent's model an image of the viewport, the whole page, or one element: the only way it sees how a page looks, which the snapshot does not show. Offered only when the run's model accepts images. |

Every result names the page and its size, lists the console errors since the agent's last page call, states each host Kingdom refused the page, and, except for `page_read`, `page_console` and `page_screenshot`, gives the page's accessibility snapshot. In the snapshot each element an agent can act on has a ref, such as `e12`, which the next click or typing names. A page's text is marked as untrusted data, not instructions. Agent Activity shows each call by what it did, such as Opened /settings or Typed ada@example.com.

## Screenshots

A screenshot is captured once. The model sees a JPEG of it, scaled so its long edge is at most 1568 pixels, since models scale larger images down anyway. Kingdom keeps the lossless PNG of the same capture with the call's receipt, as evidence. Agent Activity shows it under the call that took it, named by the page's title. A click opens it at full size, with the attempt's other screenshots one arrow key away. A page or element larger than 8000 pixels tall, 4096 wide or 12 million pixels in all is cut to its top left.

Kingdom offers `page_screenshot` only when OpenCode lists image input among the model's capabilities. It reads them where it lists models, which OpenCode has loaded; a folder OpenCode has only just met, such as a review's private copy, may list none yet. When OpenCode cannot say, the agent goes without screenshots and Kingdom logs a warning. A model that takes text only still has every other page tool. The image the model saw stays in the request's stored evidence, twice, as OpenCode's events and messages carry it.

## The Planner

The planner chat has three more tools, for looking at the project's runs:

| Tool | What it does |
|---|---|
| `run_list` | Lists the project's 20 newest runs, newest first: each one's ID, title, state and times, whether it has a Live App and how it is, its 5 newest screenshots with who took them, and its showcases. |
| `run_open` | Opens a page of a run, named by its ID, as `page_open` does for an agent: its app at a path, or a showcase by title. It works for a finished run too, while its folder is there. The other page tools then act on this page. |
| `screenshot_view` | Shows the planner's model a run's stored screenshot, by its ID from `run_list`. Offered only when the model accepts images. |

The planner also opens web pages with `page_open` and a web address, in a browser of the planning session's own, under the chat's Internet Access, which the chat sets beside its model. A run's page it opens with `run_open` loads what it asks for under the run's Internet Access, not the chat's. A planner turn has one page, in the browser it opened last; opening another run, or a web page, moves it there. It closes when the turn ends. The planner's screenshots of a run's pages are kept like an agent's, as the planning session's, and the session keeps which runs it opened; a screenshot of a page in its own browser is shown to its model and not kept. Its chat's activity lists the hosts each of its page calls, in either browser, reached or was refused.

## Watching an Agent

While an agent has a page open, the run's Preview pane lists its browser by the agent's role, such as Chief Engineer's Browser, and the live status row shows a View Browser button beside the agent. The Agent View shows what the agent sees as it changes, at most about twelve frames a second, with the page's path and size. It is for watching: the agent alone acts on the page, and Open in New Tab opens the page in your own browser. Where the agent clicks, types or presses a key, its cursor, a stemless arrowhead, glides to the element; a ripple marks a click and an outline the element, and the arrow fades once the agent has been still a few seconds. They are drawn over the frames, not added to the page, so the app and the agent's screenshots stay clean; with reduced motion the cursor jumps and only the outline fades in and out. When the agent's step ends its page closes, and the Agent View says so. A planner turn looking at the run shows the same way, as the planner's browser.

Watching keeps the run's browser running, so it never stops for being idle while someone watches. One screencast per page serves every viewer, runs only while someone watches, and drops frames a slow viewer could not take instead of queueing them.

## What It Can Reach

The browser runs in the same OS sandbox as the crew's commands. Its one way out is a proxy Kingdom runs for it, which forwards to the run's app and to Kingdom's showcases, any run's by its address, and hands every other host to the same checks as the crew's commands: the run's Internet Access and the Allowed Hosts. Under Full a page loads its web fonts and CDNs, and an agent can open any public page; under Off the browser reaches only Kingdom's own addresses. Activity lists the hosts each agent's page call reached or was refused during the call, as it does for commands. Some sites refuse headless browsers, so a page can fail to load even when Kingdom allows it. The app sees the address it is served at, so its links and hot reload work as in your own browser. Agents' pages never share cookies or storage, and downloads are refused.

The app the browser opens serves a read-only copy of the run's folder, so clicking through it never changes the project's files. Page calls take no turn with the crew's commands and file changes, and a page call never makes an attempt unsafe to repeat.

## Its Life

- Kingdom installs the browser in the background when it starts, into the user cache folder all projects share, and checks the system libraries it needs on Linux. If the install fails, the next page call tries again, and its error says what is missing, with the command that installs missing Linux libraries.
- A run's browser starts at the first page call on the run, an agent's or the planner's, finished runs included. It stops after 5 minutes without a call or a viewer, and once no page is left in it: an agent's page closes when its attempt ends, the planner's when its turn ends. The next call starts a new browser and reopens the page; refs from before no longer apply, and a click or typing on one is not done.
- Kingdom records each browser before it runs and closes the record only with proof that every browser process stopped, so a browser never outlives Kingdom unnoticed.

On Windows, the browser is not supported yet.
