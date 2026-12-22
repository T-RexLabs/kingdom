# System Architecture

Kingdom runs planned work through LLM roles. One Go service serves the web app and API. The `kd` command initializes and starts Kingdom, then uses that same API for command line operations. SQLite keeps the durable work record. OpenCode runs model work in a prepared project workspace.

This guide is a map of the current system and the rules that shape it. Use the source map below when you need implementation detail.

## The Main Parts

| Part | What it does |
| --- | --- |
| Web app | Lets operators plan work, follow runs, review results, and manage connections and appearance. |
| `kd` command | Initializes a project, starts Kingdom, and gives operators command line access. |
| Go runtime | Owns workflow state, role authority, approvals, provider execution, and recovery. |
| SQLite and runtime files | SQLite records work state and audit history. Runtime files hold project changes and evidence needed to recover unfinished work. |
| OpenCode | Runs the model work assigned by Kingdom on the host. |

The web app, command line, and API all work with the same local runtime. They do not each maintain a separate view of a run.

## How Work Moves

Planning is a separate workspace where an operator can shape a task before making a Work Order. It is optional. A Work Order can also be created directly. A planner turn that fails stays in the conversation as a failed reply with its reason; the planner never sees it, and retrying it adds a new reply beside it.

The workflow definition controls which roles run and when decisions happen. In the default workflow, advisor roles help shape the plan, a plan decision comes before implementation, and the work then moves through Build, Review, validation, Open Items, and a final decision. Some stages record a decision or handoff without starting a model session. Review and validation can each be switched off for a run; a switched-off check is not part of its workflow. The workflow files define the exact steps.

For provider work, Kingdom prepares the workspace, starts the assigned OpenCode session, and records its activity and result. It checks each result against the role and node rules. Approval settings decide whether Kingdom makes the plan and final decisions automatically or pauses for the operator. Separately, a run set to Stop and Ask Me pauses for the operator when a review or validation has used all its rounds, whatever the approval setting. Review or validation can send the work back for another pass. Open Items, what only a person can approve, confirm, or decide, never send work back or block a run: Kingdom reads them from a fixed section of the plan and validation answers when it settles them, keeps that section out of text it forwards to other agents, and the optional Open Items step merges them for the operator. That step is settled without running when nothing was raised, and its failure does not fail the run.

Kingdom runs one authenticated OpenCode V2 server on loopback for model discovery and for every planning and execution request. The process entrypoint owns that server and closes it after its consumers drain. The server uses the user's OpenCode logins and their provider settings, so it offers the models their OpenCode offers. Kingdom passes those settings to it in memory and never copies credentials. The server gets its own empty configuration folder: the user's plugins, MCP servers, instructions, agents, commands, and skills, and every `CLAUDE.md`, stay out of Kingdom's requests. Discovery does not make a model request or certify provider access. The shared server disables workspace configuration and plugin discovery because shells can generate files in the workspace, so project guidance reaches agents only through the `AGENTS.md` files that OpenCode loads with a read. Automatic formatting is disabled in the server. Kingdom rejects a higher-priority configuration that enables it. Each request gets its own immutable profile, whose tools are limited to the role's capabilities, and a session. A Kingdom plugin in the server reports every file or shell tool the request attempts, and Kingdom admits the call before it runs. Shell commands run under the process guardian rather than inside OpenCode. A request is prepared and bound to its invocation before any work is sent, and it settles only from the verified terminal record of its own session. Provider-generated context, retries, and compaction checkpoints are matched to their projected records within that owned request; their scheduling and prose do not grant authority. Read-capable roles can read, glob, and grep, and managed shell commands can select existing directories within their workspace.

Agent Communication Style and Agent Guidance settings are shared workspace state. The built-in `neutral-v1` style is the default. Operators choose a workspace style on the Agents page and can edit role working guidance or select a style override. A theme revision may define a communication preference, but choosing a visual theme in a browser never applies it to agents. Protected role instructions retain identity and minimum duties; editable defaults own working methods, while Kingdom Contracts retain authority, evidence, and workflow/output obligations. User guidance is inserted literally without an Agent Guidance Scope wrapper; runtime permissions, transitions, and response validation remain enforced.

Run creation captures each role's effective settings and the protected prompt catalog revision; planning-session creation captures the Plan Author's effective settings and that catalog revision. Both snapshots are immutable and written in the same transaction as the new resource, so later edits or catalog changes affect new work without changing existing runs or sessions. OpenCode receives the captured role, style, guidance, and Kingdom Contract as the system instruction of the request's own immutable profile.

Dynamic Run Context is streamed at its workflow stage, followed by the snapshot-resolved Final Checks as the last authored section. Each provider attempt atomically captures the exact system prompt and dynamic context under its queued lease; Agent Activity displays both immutable channels, after content verification. Provider-added environment and tool prompts are outside Kingdom visibility. Planning uses one Plan Author identity and the selected mode contract, with mode-specific Final Checks appended after the complete transcript and external context. See the [prompt authoring guide](prompt-authoring.md) for the source map and change rules.

## Authority and Evidence

Kingdom owns the rules for what each role may do, which workflow transitions are legal, and whether a result is complete. Prompts guide the model, but they do not grant authority.

The runtime applies these rules:

* Run and node state changes go through the transition service and must follow the workflow.
* A run provider result belongs to its active attempt and invocation. Kingdom validates the result before it can become canonical.
* A process exit, a piece of text, or a saved file alone does not mean the work succeeded.
* If Kingdom cannot prove that a managed provider process has stopped, it keeps that attempt blocked from replacement. The shared server counts too: its guardian records it before the server runs and leaves durable stop evidence, and a server is proven stopped from that evidence or from the absence of its exact process. A shell command's guardian leaves the same evidence. If Kingdom and the guardian stopped together, Kingdom stops the command itself when it starts again, and its own proof closes the command; the attempt then settles like any request whose answer was lost. Kingdom leaves alone a command whose guardian still runs.
* Shared-provider requests have immutable invocation, lease, server-generation, location, session, profile, and request bindings. Dispatch and tool admission require that exact active owner. Cancellation closes admission; late receipts can resolve existing obligations without authorizing more work.
* A shared server's lifetime is separate from request completion. Settlement requires the request's terminal evidence and closed native-tool and command obligations. How a command ended, including a timeout or processes it left running, is tool output the agent is told and may react to. Success settlement requires only that every command either never ran or is proven stopped. A read, glob, or grep owes nothing; the unreceipted writes of a server proven stopped and its command claims that never reached a guardian are closed as unknown, because they can no longer happen and the workspace is restored or discarded unless the attempt is a promoted success. Workspace release, replacement, and planning-session deletion cannot use process-guardian closure alone.
* A request's terminal evidence is a verified record of its outcome, response, tool calls, and captured provider events. The settlement that depends on the record stores its digest, only if every projected tool matches a durable admission, so a request has terminal evidence exactly when its outcome is canonical or it was abandoned.
* Kingdom cancellation is a runtime decision independent of the provider’s raw terminal outcome. Settlement preserves both facts and still requires closed admissions and resource obligations.
* Cancellation handoffs remain discoverable while awaiting disposal, including after a stop was dispatched before a runtime restart. Observation may finish a proven-disposed handoff; it never authorizes repeating the external stop.
* Rejected provider snapshots remain unverified diagnostics; they never certify a response or tool authority. A rejected request can settle by abandonment only after its admitted effects are closed.
* A failed completion handoff without a verified provider answer retains its original evidence and settles through abandonment in the same transaction as the failed attempt, after exact ownership and closed-resource checks. Missing evidence never authorizes success.
* An attempt interrupted by Kingdom's own stop is one still running when its process ended. Startup marks such attempts before any recovery, and a graceful stop records the same outcome, so neither is mistaken for a provider failure, an unresponsive agent or an operator's cancellation. Kingdom then continues the step itself, once in a row, inside the running run: a step whose files are published resumes along a recovery edge that pins its checkpoint, under the same checks as an operator's Resume, or starts fresh only if it admitted no write and no command; any other step starts fresh. A step that cannot continue fails as before. Restart recovery is not governed by the retry policy.
* An interrupted provider attempt saves a resume checkpoint once its request, tools, and commands are proven closed and before the trusted workspace is restored. The checkpoint pins the conversation boundary and the partial-file snapshot, and the source attempt keeps its trusted base. Resume starts a new attempt with a fresh invocation, lease, profile, and request. It may adopt the conversation only along a recovery edge that pins that exact checkpoint; an operator's Resume continues every interrupted frontier step together. Partial files seed the workspace but never become trusted, and a workspace changed after the checkpoint is a conflict, not something to overwrite. A checkpoint is consumed once a resumed attempt reaches the provider; a Resume attempt that ends before that hands its checkpoint back.
* Workspace snapshots hold regular files and, on macOS and Linux, symbolic links. A link is stored as its target text, restored and published unchanged, and never followed. A link is therefore no grant: what an agent may reach through it is decided by the file tool checks and the shell sandbox. OpenCode loads `AGENTS.md` and ignore files on its own, so such a link is left out when it ends outside the project.
* On macOS and Linux file systems that keep change times, the run's own folder keeps a file record beside it: a cache of the content each file held when Kingdom last read or wrote it, with the file's identity at that moment. While no program of the run is running, restore, capture and change counting take a file's content from it only if the identity, change time included, is still the recorded one. A file whose change time is not older than a stamp taken on the folder's own file system before the walk is never recorded, and a record from another boot is ignored. A missing, damaged or unwritable record only means the files are read again. Elsewhere, Windows included, no record is kept. Snapshot blobs are verified when they are stored and whenever their bytes are copied into a folder; a file that already holds its saved content needs no blob.
* Snapshot blobs and the files of a restored folder are written as one batch, made durable before the database records the snapshot or trusts the folder: on Linux by one `syncfs(2)` of the file system, on macOS by a write barrier per file and one full flush. Until then a power loss can leave any of them unwritten under its name, so a stored blob whose bytes do not match its name is written again, and only with bytes already durable; a new blob never takes a name that is held. When the flush fails, the batch removes what it wrote, whose bytes may only be in memory. A missing blob that a snapshot already holds is recovered durably, one at a time.
* On macOS, a reviewer's or validator's private copy may take its files from the run's own folder by cloning them, but only while the run's workspace is held for reading and its target is trusted at the copy's pinned snapshot, so no program of the run is running. A clone is kept only if the file's identity once cloned is the one the folder's file record holds, and the record says that identity holds the snapshot entry's content, mode and time. Only plain files are cloned, without flags or extended attributes; every other file, and every link, is written from its verified blob, so the copy is always the one written from the snapshot. A private Git checkout made this way takes the run worktree's index only while that index holds exactly the seed and skips no entry; files the builder changed lose their stat data, files it deleted stay deleted, and seed files no snapshot holds are checked out. In every other case, and on every other platform, the copy is written from the snapshot's blobs.
* A private copy made straight from the project, such as a planning role's, keeps a file only if the file has the identity the walk saw, before and after it is copied. On macOS each plain file is cloned (`clonefile(2)`, file by file), with only its permissions and time; a file with flags or extended attributes, on a volume that cannot clone it, or so deep that its clone cannot be examined by its path, is copied byte by byte. Elsewhere the bytes go through the kernel's copy (`copy_file_range(2)` on Linux), which shares the data where the file system can, as Btrfs and XFS do.
* A run worktree and a private Git checkout keep their own Git metadata, and Kingdom refuses one whose Git directory is not its own. A project scoped below a checkout's root, which the caller names, keeps no Git metadata of its own, so Git run in it sees the whole checkout; Kingdom never takes a repository it finds around a folder as the folder's checkout, because the project may live inside another repository.
* `kd` is self-contained. It validates workflows, events, worker output and policies with the JSON Schemas built into it, and `kd init` writes its built-in default policies and workflows into the Kingdom home, where the operator may edit the policies, and reads policies only from there. Kingdom never reads its schemas or policies from its source tree or a project.
* Planning messages, planning-session role-configuration snapshots, run configuration snapshots, and run activity are persisted so they can be inspected and recovered after a restart.

SQLite is the durable record for workflow state and audit history. Files under Kingdom's runtime and workspace directories support project work and recovery. On startup, Kingdom reconciles unfinished work before it resumes dispatch.

Canonical request content stays immutable while referenced. Planning sessions own their title, message, draft, and planner-activity content, including its chunks and activity digests; deleting a session removes those owned records. A remaining reference from another resource blocks that deletion, preserving shared content.

## Trust Boundaries

Kingdom currently runs on one host, with state stored in SQLite. The installed server listens on loopback, and Kingdom does not provide scheduling across hosts or enterprise identity management.

The shared OpenCode server and its file tools run on the host. Before Kingdom admits a file tool call, it resolves every path the call names and every `AGENTS.md` that OpenCode loads with a read, links included. It refuses a path outside the prepared workspace or inside `.kingdom`. A request that can run commands may also not search with an ignore file linked from outside. File tools cannot change `.git`, and searches leave out `.kingdom`. A request's file tools and shell commands never run at the same time, so a command cannot replace a path that was just checked.

The managed shell bridge is the OS sandbox boundary. The bridge derives the filesystem scope from the prepared workspace and the network scope from the claimed invocation's canonical workflow role and node class. Each native launcher applies those scopes before releasing the shell. The guardian retains durable ownership and keeps the attempt blocked when it lacks proof that the command tree stopped.

The proof covers every process a sandboxed command started, also detached ones. Linux gives each command its own PID namespace and Windows its own Job Object. macOS has neither, so each command's Seatbelt profile grants a name that no other profile has, and the guardian asks the kernel which processes have it. A process cannot leave or change its sandbox. The semaphores that Python's `multiprocessing` uses are the one resource that macOS commands share with the host, and an Intel program on Apple silicon also reaches Rosetta's translation service, `com.apple.oahd`, which macOS grants every translated process. A command has stopped when two scans in a row find none of its processes. Linux and Windows end a command with its guardian. On macOS a command whose guardian was killed with Kingdom keeps running until Kingdom starts again in that project and stops it.

Sandboxed shells receive a minimal environment and private home and scratch directories per agent request. All of the request's commands share them, so temporary files and tool caches last between its commands. They are removed when the request ends and every command that used them is proven stopped. The agent's prompt names this temporary directory in place of OpenCode's own, which no agent can reach. The platform policy limits remote connections to the command-scoped broker. The broker checks the CONNECT hostname and initial TLS server name, then tunnels to a checked address. The encrypted HTTP request, including its authority, stays between the shell and the TLS frontend. The OpenCode server and its configured plugins remain trusted host processes.

OpenCode is the supported provider engine. GitHub Issues can be imported as project context; Kingdom does not write changes back to GitHub.

## Where to Look in the Code

| If you are changing | Start here |
| --- | --- |
| Startup and service assembly | `internal/cli/install_mode.go` and `cmd/kingdomd/main.go` |
| HTTP routes and request handling | `internal/api/` and `contracts/openapi/openapi.yaml` |
| Durable state, transitions, and audit | `internal/state/` |
| Workflow rules and bundled workflows | `internal/core/workflow/` and `internal/bootstrapassets/files/workflows/` |
| Scheduling, execution, workspaces, and recovery | `internal/orchestration/` |
| OpenCode sessions and process supervision | `internal/providers/opencode/` and `internal/processguardian/` |
| Provider request ownership, admission, and settlement | `internal/execution/providerrequest/` |
| Planning and its activity protocol | `internal/planning/` and `internal/acp/` |
| GitHub issue context | `internal/external/github/` and `internal/api/server_external.go` |
| Themes and appearance | `internal/theme/`, `web/src/theme/`, and `contracts/theme/` |

## More Specific Guides

The architecture guide should stay stable as implementation details change. Use the focused references for details that change more often:

* [Workflows, approvals, results, and recovery](how-runs-work.md)
* [Runtime configuration](config-reference.md)
* [GitHub connection setup](github-connections-runbook.md)
* [Theme behavior and authoring](themes.md)
* [Prompt source and authoring rules](prompt-authoring.md)
* The files in `policies/` for role authority, provider behavior, communication, and retries
* The JSON files in `internal/bootstrapassets/files/workflows/` for the exact built in workflow steps
