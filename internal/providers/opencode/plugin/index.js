// Kingdom's bridge into a managed OpenCode server. It owns no policy: Kingdom
// decides every admission, and this plugin only forwards exact identities and
// refuses to run a tool Kingdom has not granted.
import crypto from "node:crypto"
import fs from "node:fs/promises"
import os from "node:os"
import path from "node:path"

// The server evaluates this module once per location, but tool processes
// inherit the server environment, so the credential is read once, removed from
// the environment, and kept for the later locations.
const CONFIGURATION = Symbol.for("kingdom.runtime.configuration")
const NAMES = ["KINGDOM_AUTHORITY_URL", "KINGDOM_AUTHORITY_TOKEN", "KINGDOM_INSTANCE_ID", "KINGDOM_OUTBOX_DIR", "KINGDOM_TOOLS"]
globalThis[CONFIGURATION] ??= (() => {
  const values = NAMES.map((name) => process.env[name])
  for (const name of NAMES) delete process.env[name]
  return values
})()
const [authority, token, instanceID, outbox, toolList] = globalThis[CONFIGURATION]

// Kingdom's tools for looking at the pages a run's work forms, in a browser
// Kingdom runs for the run. OpenCode names each after its namespace and name,
// such as page_open, and offers them only to a profile granted the page
// action. Every call returns the page as text, which comes from the page and
// is untrusted.
const PAGE_TOOLS = [
  {
    name: "open",
    description:
      "Open a page of the run's app in a browser of your own, or one of the run's showcases. The app is the dev server the workspace declares under preview in kingdom.yaml; Kingdom starts it if it does not run and waits until it answers. This browser reaches only the run's app and showcases, so what the page loads from the internet, such as a web font, does not load here, though it does in a person's browser. Returns the page's accessibility snapshot, in which each element you can act on has a ref such as e12.",
    input: {
      type: "object",
      properties: {
        path: { type: "string", description: "A path on the app, such as / or /settings?tab=2. Defaults to /." },
        showcase: { type: "string", description: "The title of one of the run's showcases, to open its newest version instead of the app." },
      },
      additionalProperties: false,
    },
  },
  {
    name: "snapshot",
    description: "Read the page you have open again, as an accessibility snapshot with a ref for each element you can act on.",
    input: { type: "object", properties: {}, additionalProperties: false },
  },
  {
    name: "click",
    description: "Click the element with a ref from your latest snapshot, as a person would. Returns the page after the click.",
    input: {
      type: "object",
      properties: { ref: { type: "string", description: "The element's ref, such as e12." } },
      required: ["ref"],
      additionalProperties: false,
    },
  },
  {
    name: "type",
    description: "Replace the text of the field with a ref from your latest snapshot, as a person typing would. Returns the page after typing.",
    input: {
      type: "object",
      properties: {
        ref: { type: "string", description: "The field's ref, such as e12." },
        text: { type: "string", description: "The text the field should hold." },
        submit: { type: "boolean", description: "Press Enter after typing." },
      },
      required: ["ref", "text"],
      additionalProperties: false,
    },
  },
  {
    name: "press",
    description: "Press one key on the element that has focus: a character, or a key name such as Enter, Tab, Escape or ArrowDown. Returns the page after the key.",
    input: {
      type: "object",
      properties: { key: { type: "string", description: "The character or key name." } },
      required: ["key"],
      additionalProperties: false,
    },
  },
  {
    name: "resize",
    description: "Set the size of your page's viewport in CSS pixels, to see the page at another width, such as 390 for a phone or 768 for a tablet. Your page starts at 1280 by 800.",
    input: {
      type: "object",
      properties: {
        width: { type: "integer", description: "The viewport width, 200 to 4096." },
        height: { type: "integer", description: "The viewport height, 200 to 4096." },
      },
      required: ["width", "height"],
      additionalProperties: false,
    },
  },
  {
    name: "screenshot",
    // Only a profile whose model accepts images is granted this action.
    permission: "screenshot",
    description:
      "Look at the page you have open as an image: the viewport, the whole page, or one element. Use it to check how the page looks to a person, such as its layout, spacing, colors and what overflows. A full page taller than 8000 pixels is cut at its top 8000, and a large image is scaled down for you, so for detail look at the viewport or an element.",
    input: {
      type: "object",
      properties: {
        fullPage: { type: "boolean", description: "Capture the whole scrollable page instead of the viewport." },
        ref: { type: "string", description: "Capture only the element with this ref from your latest snapshot, such as e12." },
      },
      additionalProperties: false,
    },
  },
  {
    name: "console",
    description: "Read the console errors, failed loads and dialogs of your page since your last page call, without a snapshot.",
    input: { type: "object", properties: {}, additionalProperties: false },
  },
]

// The tools Kingdom runs that this plugin forwards to it; each has its own
// implementation below.
const KINGDOM_RUN_TOOLS = new Set(["shell", "showcase_publish", ...PAGE_TOOLS.map((tool) => "page_" + tool.name)])

// The shell tool as Kingdom runs it. The default and the maximum timeout are
// Kingdom's (commands.go), which applies them.
const SHELL_DESCRIPTION = [
  "Run a shell command in the project and return its output.",
  "Commands run with /bin/sh, or cmd.exe on Windows.",
  "Quote file paths that contain spaces or special characters.",
  "Prefer the dedicated tools to shell commands for reading, searching and changing files.",
  "A command is stopped when its timeout passes. The default is 2 minutes, so give installs, builds and test suites that take longer a timeout that fits them, up to 2 hours.",
  "There is no background mode: a command that does not exit on its own, such as a server or a watcher, is stopped at its timeout.",
  "The output is the command's standard output followed by its standard error, each cut off after 64 KB.",
].join(" ")
const SHELL_INPUT = {
  type: "object",
  properties: {
    command: { type: "string", description: "The shell command to run." },
    workdir: { type: "string", description: "The folder to run the command in, inside the project. Defaults to the project folder. Prefer this to changing folders in the command." },
    timeout: { type: "integer", minimum: 1, description: "Milliseconds after which the command is stopped. Defaults to 120000 (2 minutes); at most 7200000 (2 hours)." },
  },
  required: ["command"],
  additionalProperties: false,
}

// Kingdom's tool registry names every tool; this plugin keeps no list of its
// own. OpenCode runs its own tools only after Kingdom grants the exact call. A
// list the plugin cannot honour is refused whole, and setup does not start, so
// a misread list can never leave a stock tool running without a grant.
function readTools(text) {
  let tools
  try {
    tools = JSON.parse(text)
  } catch {
    return undefined
  }
  if (!Array.isArray(tools) || tools.length === 0) return undefined
  const honoured = (tool) => typeof tool?.name === "string" && tool.name !== "" && (tool.runner === "opencode" || (tool.runner === "kingdom" && KINGDOM_RUN_TOOLS.has(tool.name)))
  return tools.every(honoured) ? tools : undefined
}
const TOOLS = readTools(toolList)
const OPENCODE_TOOLS = (TOOLS ?? []).filter((tool) => tool.runner === "opencode").map((tool) => tool.name)
// The only tools a managed server keeps: each one runs only through Kingdom.
// OpenCode files its own tools under broad permissions (its worktree removal
// counts as an edit), so a role's permissions alone would offer tools that
// Kingdom never sees. The server loads no other plugin or MCP server, so every
// tool exists before this plugin's transform removes it.
const MANAGED_TOOLS = new Set((TOOLS ?? []).map((tool) => tool.name))
// The tool that publishes a page for people to view in Kingdom. OpenCode names
// it after its namespace and name, showcase_publish, and offers it only to a
// profile granted the showcase action.
const SHOWCASE_TOOL = {
  name: "publish",
  description:
    "Publish a page for people to view in Kingdom. The page is one self-contained HTML document: inline its CSS and JavaScript and embed images as data: URLs, because it cannot load anything from the network. Publishing again with the same title adds a new version of that page.",
  input: {
    type: "object",
    properties: {
      title: { type: "string", description: "A short title that names the page." },
      html: { type: "string", description: "The complete HTML document." },
    },
    required: ["title", "html"],
    additionalProperties: false,
  },
}
const PATCH_HEADERS = ["*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "]
const SEARCH_LIMIT = 100
const WIDEST_SEARCH = 10_000
// OpenCode's default tool output size. A result whose truncation Kingdom
// reports is not trimmed by OpenCode, so Kingdom keeps its own text within it.
const SEARCH_OUTPUT_BYTES = 51_200
const RECEIPT_ATTEMPTS = 3
const RECEIPT_RETRY_MS = 40
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function call(route, body, signal = AbortSignal.timeout(20_000)) {
  const response = await fetch(authority + route, {
    method: "POST",
    headers: { "Content-Type": "application/json", Authorization: "Bearer " + token },
    body: JSON.stringify(body),
    signal,
  })
  const data = await response.json()
  // Kingdom reports a refusal in the body, also after a heartbeat has already
  // committed the status as OK.
  if (!response.ok || data.error) throw new Error(data.error || "Kingdom rejected the request")
  return data
}

async function syncDirectory() {
  const handle = await fs.open(outbox, "r")
  try {
    await handle.sync()
  } finally {
    await handle.close()
  }
}

// A receipt is saved before delivery is attempted, so Kingdom can recover it
// even if this process or the authority is unavailable.
async function persistReceipt(receipt) {
  const target = path.join(outbox, receipt.grantID + ".json")
  const temporary = target + "." + crypto.randomUUID() + ".tmp"
  const handle = await fs.open(temporary, "wx", 0o600)
  try {
    await handle.writeFile(JSON.stringify(receipt))
    await handle.sync()
  } finally {
    await handle.close()
  }
  await fs.rename(temporary, target)
  await syncDirectory()
  return target
}

async function deliverReceipt(receipt, target) {
  for (let attempt = 1; ; attempt++) {
    try {
      const result = await call("/v1/tool/finish", receipt)
      if (!result.acknowledged) throw new Error("Receipt was not acknowledged")
      if (target) {
        await fs.rm(target, { force: true })
        await syncDirectory()
      }
      return
    } catch (error) {
      if (attempt === RECEIPT_ATTEMPTS) throw error
      await sleep(RECEIPT_RETRY_MS)
    }
  }
}

// A patch names its paths in header lines. They are read with the same trimming
// as OpenCode's parser, so Kingdom checks exactly the paths it will use. Inside
// an update, a line that starts with a space is file content.
function toolPaths(name, input) {
  if (name !== "patch") return [input.path ?? "."]
  const paths = []
  let updating = false
  for (const line of input.patchText.split("\n")) {
    const text = line.trim()
    const header = PATCH_HEADERS.find((candidate) => text.startsWith(candidate))
    if (!header || (updating && line.startsWith(" "))) continue
    updating = header === "*** Update File: " || header === "*** Move to: "
    paths.push(text.slice(header.length).trim())
  }
  return paths
}

const kingdomState = (file) => file.split(/[\\/]/).some((part) => part.toLowerCase() === ".kingdom")

// Kingdom's state is not part of the project. A search with its own file filter
// cannot exclude it and is cut off before its results can be filtered, so it
// widens until enough of the project is found or it would hold too much.
async function searchProject(name, location, execute, input, context) {
  const search = name === "grep" && !input.include ? { ...input, include: "!**/.kingdom" } : input
  const pathOf = name === "grep" ? (match) => match.entry.path : (entry) => entry.path
  const wanted = input.limit ?? SEARCH_LIMIT
  for (let limit = wanted; ; limit = Math.min(limit * 10, WIDEST_SEARCH)) {
    const result = await execute({ ...search, limit }, context)
    const visible = result.output.filter((item) => !kingdomState(pathOf(item)))
    if (limit === wanted && visible.length === result.output.length) return result
    // A full page means the search may have stopped at its limit. OpenCode's
    // own truncated flag also counts its printed text running over the output
    // size, and Kingdom prints the filtered results itself.
    const cut = result.output.length >= limit
    if (visible.length <= wanted && cut && limit < WIDEST_SEARCH) continue
    const output = visible.slice(0, wanted)
    const { content, truncated } = searchText(name, location, output, cut || visible.length > wanted)
    return { output, content, metadata: { ...result.metadata, [name === "grep" ? "matches" : "count"]: output.length, truncated } }
  }
}

// searchText renders results the way OpenCode's own search tools do, within
// the same output size: results that do not fit are left out and reported.
function searchText(name, location, output, cut) {
  const lines = name === "grep" ? [output.length ? `Found ${output.length} matches` : "No matches found"] : output.length ? [] : ["No files found"]
  const note = (shown) => `(Results are truncated: showing first ${shown} results. Consider using a more specific path or pattern.)`
  const budget = SEARCH_OUTPUT_BYTES - Buffer.byteLength("\n\n" + note(output.length))
  let size = lines.reduce((total, line) => total + Buffer.byteLength(line) + 1, 0)
  let file
  let shown = 0
  for (const item of output) {
    const added = []
    if (name === "glob") {
      added.push(path.resolve(location, item.path))
    } else {
      if (item.entry.path !== file) {
        if (file !== undefined) added.push("")
        added.push(path.resolve(location, item.entry.path) + ":")
      }
      added.push(`  Line ${item.line}: ${item.text}`)
    }
    const bytes = added.reduce((total, line) => total + Buffer.byteLength(line) + 1, 0)
    if (size + bytes > budget) break
    size += bytes
    lines.push(...added)
    if (name === "grep") file = item.entry.path
    shown++
  }
  const truncated = cut || shown < output.length
  if (truncated) lines.push("", note(shown))
  return { content: lines.join("\n"), truncated }
}

const objectSchema = (properties, required) => ({ type: "object", properties, required, additionalProperties: false })
const profileSchema = objectSchema({ profileID: { type: "string" } }, ["profileID"])

export default {
  id: "kingdom.runtime",
  async setup(ctx) {
    if (!authority || !token || !instanceID || !outbox || !TOOLS) throw new Error("Kingdom runtime configuration is missing or invalid")
    const location = ctx.location.directory
    const generation = crypto.randomUUID()
    // Profiles are never redefined: the server resolves an agent by ID at every
    // step, so a changed definition would alter a request that is running.
    const active = new Map()
    const retired = new Set()
    let closed = false

    const refuseRetired = (context) => {
      if (closed || retired.has(context.agent)) throw new Error("Kingdom profile is no longer active")
    }
    // Only a registered request profile may run a tool, so nothing runs without
    // Kingdom's admission.
    const identityFor = (context) => {
      refuseRetired(context)
      const profile = active.get(context.agent)
      if (!profile) throw new Error("Only Kingdom request profiles may run tools")
      return { instanceID, generation, location, sessionID: context.sessionID, profileID: context.agent, requestID: profile.requestID }
    }

    const rpc = await ctx.rpc.register(
      {
        id: "kingdom",
        methods: {
          register: {
            input: objectSchema(
              {
                profileID: { type: "string" },
                requestID: { type: "string" },
                system: { type: "string" },
                actions: { type: "array", items: { type: "string" } },
                environment: { type: "string" },
              },
              ["profileID", "requestID", "system", "actions", "environment"],
            ),
            output: objectSchema({ instanceID: { type: "string" }, generation: { type: "string" }, location: { type: "string" } }, ["instanceID", "generation", "location"]),
          },
          retire: { input: profileSchema, output: objectSchema({ retired: { type: "boolean" } }, ["retired"]) },
        },
        events: {},
      },
      {
        register: async ({ profileID, requestID, system, actions, environment }) => {
          if (closed || active.has(profileID) || retired.has(profileID)) throw new Error("Kingdom profile identity is already used")
          const registration = await ctx.agent.transform((editor) =>
            editor.update(profileID, (agent) => {
              agent.mode = "primary"
              agent.system = system
              agent.description = "Kingdom request " + requestID
              agent.permissions = [
                { action: "*", resource: "*", effect: "deny" },
                ...actions.map((action) => ({ action, resource: "*", effect: "allow" })),
              ]
            }),
          )
          active.set(profileID, { requestID, registration, environment })
          return { instanceID, generation, location }
        },
        retire: async ({ profileID }) => {
          const profile = active.get(profileID)
          if (!profile) return { retired: false }
          // Retire first: an admission racing the registry removal is refused.
          active.delete(profileID)
          retired.add(profileID)
          await profile.registration.dispose()
          return { retired: true }
        },
      },
    )

    // OpenCode tells every agent to use its own temporary directory, which no
    // Kingdom agent can reach. A profile's line names its request's directory
    // instead, or the line is dropped for a profile without a shell. A shell
    // profile gets its line even when OpenCode names no directory.
    const opencodeTemporary = path.join(os.tmpdir(), "opencode")
    const serverTemporary = await fs.realpath(opencodeTemporary).catch(() => opencodeTemporary)
    const nameRequestTemporary = (request) => {
      const profile = active.get(request.agent)
      if (!profile) return
      const replacement = profile.environment ? [profile.environment] : []
      let named = false
      for (const part of request.system) {
        if (part.type !== "text" || !part.text.includes(serverTemporary)) continue
        part.text = part.text.split("\n").flatMap((line) => (line.includes(serverTemporary) ? replacement : [line])).join("\n")
        named = true
      }
      if (!named && profile.environment) request.system.push({ type: "text", text: profile.environment.trim() })
    }
    const prompts = await Promise.all(["context", "generate", "compaction"].map((name) => ctx.session.hook(name, nameRequestTemporary)))

    const tools = await ctx.tool.transform((editor) => {
      for (const tool of editor.list()) if (!MANAGED_TOOLS.has(tool.id)) editor.remove(tool.id)
      for (const name of OPENCODE_TOOLS) {
        editor.update(name, (tool) => {
          const stockExecute = tool.execute
          const runTool = name === "grep" || name === "glob" ? (input, context) => searchProject(name, location, stockExecute, input, context) : stockExecute
          tool.execute = async (input, context) => {
            const identity = identityFor(context)
            // Admission waits for a running command. It is never abandoned, because
            // a grant without a receipt would keep the request from settling.
            const grant = await call(
              "/v1/tool/admit",
              { identity, messageID: context.messageID, callID: context.id, tool: name, input, paths: toolPaths(name, input) },
              null,
            )
            if (!grant.execute) throw new Error("Tool call was already admitted; refusing to run it again")
            let started = false
            let outcome = "aborted"
            try {
              refuseRetired(context)
              started = true
              try {
                const result = await runTool(input, context)
                outcome = "completed"
                return result
              } catch (error) {
                outcome = "failed"
                throw error
              }
            } finally {
              const receipt = { identity, grantID: grant.grantID, identityDigest: grant.identityDigest, outcome, started }
              // A receipt that cannot be saved can still be delivered.
              await deliverReceipt(receipt, await persistReceipt(receipt).catch(() => undefined))
            }
          }
        })
      }
      // Kingdom runs every command itself, so the tool tells the agent Kingdom's
      // rules instead of OpenCode's: no background mode, and a timeout that
      // stops the command. Kingdom decides the timeout from this input.
      editor.update("shell", (tool) => {
        tool.description = SHELL_DESCRIPTION
        tool.input = SHELL_INPUT
        tool.execute = async (input, context) => {
          const identity = identityFor(context)
          await ctx.permission.assert({
            sessionID: context.sessionID,
            agent: context.agent,
            source: { type: "tool", messageID: context.messageID, id: context.id },
            action: "shell",
            resources: [input.command],
            save: [],
          })
          const cancel = () => void call("/v1/command/cancel", { identity }).catch(() => {})
          context.signal.addEventListener("abort", cancel, { once: true })
          try {
            const started = performance.now()
            const result = await call(
              "/v1/command/invoke",
              { identity, messageID: context.messageID, callID: context.id, command: input.command, cwd: path.resolve(location, input.workdir || "."), toolInput: input },
              context.signal,
            )
            const exitCode = result.exit < 0 ? null : result.exit
            return {
              // OpenCode V2 releases use both exit and exitCode in their shell schemas.
              output: { output: result.output, exit: result.exit, exitCode, truncated: result.truncated, wallTimeSeconds: (performance.now() - started) / 1000 },
              content: [result.output, result.notice].filter(Boolean).map((text) => ({ type: "text", text })),
              metadata: { guardID: result.guardID, status: "completed", exit: result.exit, quiescent: result.quiescent, truncated: result.truncated },
            }
          } finally {
            context.signal.removeEventListener("abort", cancel)
          }
        }
      })
      editor.add({
        ...SHOWCASE_TOOL,
        options: { namespace: "showcase", permission: "showcase", codemode: false },
        execute: async (input, context) => {
          const identity = identityFor(context)
          await ctx.permission.assert({
            sessionID: context.sessionID,
            agent: context.agent,
            source: { type: "tool", messageID: context.messageID, id: context.id },
            action: "showcase",
            resources: [input.title],
            save: [],
          })
          const result = await call("/v1/showcase/publish", { identity, messageID: context.messageID, callID: context.id, input }, context.signal)
          return { content: [{ type: "text", text: result.text }], metadata: {} }
        },
      })
      for (const { permission = "page", ...page } of PAGE_TOOLS) {
        const name = "page_" + page.name
        editor.add({
          ...page,
          options: { namespace: "page", permission, codemode: false },
          execute: async (input, context) => {
            const identity = identityFor(context)
            await ctx.permission.assert({
              sessionID: context.sessionID,
              agent: context.agent,
              source: { type: "tool", messageID: context.messageID, id: context.id },
              action: permission,
              resources: [name],
              save: [],
            })
            // Opening the app may wait for it to install and start, so the
            // call lasts as long as the tool call does.
            const result = await call("/v1/page/invoke", { identity, messageID: context.messageID, callID: context.id, tool: name, input }, context.signal)
            const content = [{ type: "text", text: result.text }]
            if (result.image) content.push({ type: "file", uri: "data:image/jpeg;base64," + result.image, mime: "image/jpeg", name: "screenshot.jpg" })
            return { content, metadata: {} }
          },
        })
      }
    })

    return async () => {
      closed = true
      for (const prompt of prompts) await prompt.dispose()
      await tools.dispose()
      for (const profile of active.values()) await profile.registration.dispose()
      await rpc.dispose()
    }
  },
}
