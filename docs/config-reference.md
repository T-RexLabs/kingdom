# Configuration

Kingdom reads its local settings from `.kingdom/config.yaml` when `kd summon` starts. `kd init` creates this file with values that work for a local setup. Most operators can leave it as it is.

Edit the file when you want to change where runs publish their work, whether Kingdom pauses for approval, which host toolchains a shell can read, or how Kingdom finds OpenCode. A setting in this file is a default for the local runtime. Changing it does not rewrite choices already saved on a run.

Unknown fields are rejected. Keep the field names and nesting shown below.

## Example

This shows the supported shape. `kd init` writes the local paths for your project and includes the official public GitHub App identifiers by default.

```yaml
version: v1
kingdom_home: /path/to/project/.kingdom
db_path: /path/to/project/.kingdom/kingdom.db

governance:
  autonomous_approvals: true

publish:
  mode: direct
  worktree_retention: 1h

server:
  listen: 127.0.0.1:8080
  base_path: /api/v1

provider:
  engine: opencode
  governance_mode: autonomous
  binary_path: ""

github:
  shared_app:
    slug: kingdom-issue-importer
    client_id: Iv23li1tLBTzhr70LA1J
```

## Settings

### Local files

`version` is written as `v1`. `kingdom_home` points to the local `.kingdom` directory, and `db_path` points to the SQLite database. These paths decide which local Kingdom data the runtime opens, so leave them as written unless you are deliberately moving that data.

### Approvals

`governance.autonomous_approvals` defaults to `true`. Kingdom moves through its plan and final approval gates without pausing. Set it to `false` to have Kingdom wait for you at both gates. This is the default for new runs; it does not change runs that already exist.

### Where run changes go

`publish.mode` is `direct` by default. Use `git_worktree` to keep each run's work in its own Git worktree. It requires a Git repository with a working tree. Bare repositories cannot use this mode.

`publish.worktree_retention` defaults to `1h`. Set a positive duration such as `30m` or `2h` to choose how long to keep each run worktree after its run ends. Set it to `never` to turn off automatic cleanup. This setting only applies when `publish.mode` is `git_worktree`.

### Local web address

`server.listen` defaults to `127.0.0.1:8080`. Installed Kingdom listens on loopback only. Use a loopback IP address such as `127.0.0.1` or `::1`; Kingdom refuses `localhost`, which it keeps for agent content, and redirects a browser that opens it on `localhost` to its loopback address. The `--listen`, `--host`, and `--port` options to `kd summon` can override the address for that process without changing this file.

`server.base_path` defaults to `/api/v1` and must be a valid path prefix. Kingdom adds a leading slash to values such as `v1`, but rejects the root path, malformed paths, and paths that conflict with Kingdom's web routes or static assets. Kingdom uses this path for API and browser requests. Keep the default unless you have a specific reason to serve the API under another path.

### OpenCode

`provider.engine` must be `opencode`. There is no other supported engine.

`provider.governance_mode` must be `autonomous`. Manual provider governance is not implemented.

`provider.binary_path` is optional. Set it when the `opencode` binary is not available on your `PATH`.

Kingdom requires OpenCode V2 (2.x). It runs one local OpenCode server on loopback and uses it to list models and to run every planning and execution request. Kingdom uses your OpenCode sign-ins and API keys, and the provider settings in your user-level OpenCode configuration (`provider`, `providers`, `enabled_providers`, `disabled_providers`, and `provider.use` policies), so it offers the models your OpenCode offers. It reads them from your global `opencode.json` and `opencode.jsonc`, `OPENCODE_CONFIG`, and `OPENCODE_CONFIG_CONTENT` in that order, as OpenCode does: a later provider definition overrides an earlier one key by key, and every source's provider rules apply. A source written with a `{file:}` or `{env:}` reference outside a string is skipped. It does not load your plugins, MCP servers, instructions, agents, commands, skills, or any `CLAUDE.md`, and models that only a plugin adds are not available. Kingdom disables workspace OpenCode configuration and plugin discovery. Move any project-level provider definitions you want Kingdom to use into your user configuration. A new sign-in is available right away; restart Kingdom after changing provider settings. Kingdom leaves account credentials in OpenCode and writes its managed profiles through the server. A listed model can fail if its provider is unavailable or access has changed. Refreshing the model list reads the catalog without restarting active OpenCode locations.

Kingdom gives each request its own temporary agent profile and installs a small plugin in its own state directory so it can admit and record the file and shell tools a request uses. Shell commands run under Kingdom's process supervision. Requests that call other tools are refused.

Kingdom disables automatic formatting in the server. If administrator configuration overrides this setting, Kingdom reports a configuration error and does not start work. It also reports an error when the Kingdom plugin does not load or when the server's event stream is interrupted, because it can no longer prove what a request did. Interrupted work fails once nothing it started can still run. Until then the run stays blocked; see [Paused and blocked steps](how-runs-work.md#paused-and-blocked-steps). Explicit formatter commands remain separate from automatic formatting.

### Shell Sandbox

Every managed shell command requires native isolation. A failed capability check blocks shell-capable work and reports the prerequisite that failed. Read-only planning and model discovery can still run through the shared OpenCode server.

| Platform | Prerequisites |
| --- | --- |
| Linux | On AMD64 or ARM64, install Bubblewrap 0.12.0 or later in a system executable directory. The kernel must be Linux 5.8 or later, so that a failed write is reported when Kingdom flushes a batch of files, allow user, PID, and network namespaces, and support PID file descriptors. |
| macOS | The OS must provide Seatbelt through `/usr/bin/sandbox-exec`. Kingdom checks that it can find and stop every process a command starts. This uses a macOS function that Apple does not document. If a macOS release changes it, Kingdom refuses shell commands. Seatbelt can allow a port only on every address of the Mac, so the HTTPS broker listens on loopback and also holds its port on every IPv4 and IPv6 address while a command can use it. Another program can then take that port only by binding one exact address other than `127.0.0.1` with address reuse. A command with HTTPS access can also ask macOS's certificate trust agent to verify certificates, which Go programs need. A command cannot open a local server or connect to one, so tests that start a web server fail. On Apple silicon, Intel programs run through Rosetta when it is installed, and macOS lets them reach Rosetta's translation service, which the sandbox cannot refuse. |
| Windows | Use a serviced Windows 11 build with native ProcessContainer support. Approved HTTPS access requires Kingdom's Windows package identity and its broker firewall authorization. See [Windows Shell Sandbox](windows-sandbox.md). |

Shells can read and write their prepared project files, a temporary folder private to each agent step, and a home folder shared by the steps of one run. Package caches such as npm's, pnpm's, Go's, uv's, Cargo's and Maven's land in that home, so a run's builder and validators download each dependency once; the home, in Kingdom's folder in your user cache folder, is deleted when the run ends. When a project's `.kingdom` folder goes, through `kd clean` or by deleting the project, `kd clean` or the next start of any Kingdom deletes that project's homes. A project that was moved, or that sits on a disk that isn't mounted, looks the same, so if another Kingdom starts first its unfinished runs download their packages again. A protected path may not cover that folder. Host credentials, Kingdom runtime state, and Git metadata are excluded. Commands that depend on repository metadata, such as `git status`, fail inside the shell.

On macOS and Windows, shell preparation rejects multiply linked workspace files. If a dependency install produced hard links, reinstall dependencies in a fresh workspace using a package-manager copy mode. With pnpm, set `packageImportMethod: copy` in `pnpm-workspace.yaml` before creating `node_modules`. Lifecycle scripts can create their own links, so check that the resulting workspace files have a single link before retrying.

On Linux, keep configured Kingdom and OpenCode state outside the writable workspace. Bubblewrap masks existing reserved entries and sets `GOFLAGS=-buildvcs=false` so Go builds can run with the Git metadata masked. If a configured protected path inside the workspace is absent and cannot be covered by an existing mask, Kingdom refuses the launch. Commands can create ordinary project files with previously unused reserved names, and Kingdom keeps project-local OpenCode discovery disabled. WSL 2 configurations with nested host mounts under the system runtime paths can fail the Bubblewrap capability check.

On macOS and Linux, shells find the tools on the `PATH` Kingdom started with, in the same order, so restart Kingdom after installing, upgrading or removing a tool or a version. Kingdom shares each folder on that `PATH` read-only, together with the folder each of its programs really lives in. For a `bin` folder it also shares the install folder around it, such as a Homebrew prefix or an nvm version folder, except that folder's `var`, where databases keep their data. Install folders directly inside your home folder or the filesystem root, such as `~/.local`, `~/.cargo` or `/snap`, are never shared, because they also hold credentials and application data; only their `bin` folder is. Inside your home folder, a program that lives outside a `bin` folder, such as one in an application's settings folder, is not shared. Kingdom leaves out relative folders, folders that overlap the project or its own files, temporary and runtime folders (so NixOS's `/run/current-system/sw/bin` needs `toolchain_roots`), folders the Linux sandbox can't mount, and the `shims` folders of version managers other than those below, such as asdf's and mise's. A command then finds the next match on `PATH`, if any. The Tools page lists every folder on that `PATH` with whether agents get it, and why not; the server log also lists each folder left out.

Some toolchains' programs find their runtimes outside `PATH`, and Kingdom shares those read-only too, under the same rules. A JDK named by `JAVA_HOME`, such as SDKMAN's current Java, is shared and `JAVA_HOME` is set, so `java` and build tools find it. rustup's installed toolchains (in `RUSTUP_HOME` or `~/.rustup`) are linked into each run's home with your default; a toolchain a project pins that isn't installed is downloaded into that run's home, never into yours, but components can't be added to an installed toolchain from a shell. uv's installed Pythons (in `UV_PYTHON_INSTALL_DIR`, or `uv/python` in your data folder) are shared and Python downloads are turned off, so a Python a project pins must already be installed. The shims of pyenv, rbenv, nodenv, goenv and jenv keep their place on `PATH`; they pick the version a project pins from the manager's folder, such as `~/.pyenv`, so Kingdom shares that folder whole, with the folders linked versions live in and the manager's own install folder, and sets the manager's root variable, such as `PYENV_ROOT`. It is the one folder directly inside your home that is shared whole, and only when its shims name it. Linked versions and the manager's own install folder are shared only when they are outside your home folder and not directly inside the filesystem root. Only installed versions are used: the folder is read-only, so a shell can't install a version, change the global one, or install packages into a version, such as `gem install` or a global `pip` or `npm -g` install; use a virtual environment or the project's own folder. Java programs reach the proxy only through a JDK named by `JAVA_HOME`, so with jenv alone they can't download. The pnpm and Yarn versions corepack installed (in `COREPACK_HOME`, or `node/corepack` in your cache folder) are linked into each run's home with your default versions; a version a project pins that isn't installed is downloaded into that run's home, never into yours. The Tools page lists each toolchain found.

JVMs ignore the shell's `HTTPS_PROXY`, so Kingdom points them at the command's proxy itself. When Kingdom starts it compiles a small Java agent with that JDK's `javac` and keeps it in Kingdom's folder in your user cache folder. A networked command's `JAVA_TOOL_OPTIONS` loads the agent, which gives Java's built-in HTTP client and Gradle the proxy and its credential; each JVM prints a `Picked up JAVA_TOOL_OPTIONS` line on standard error. On macOS these JVMs use IPv4 only, so they can't reach `[::1]`. Programs that use Java's newer `java.net.http.HttpClient` must set their own authenticator. Maven reads proxies only from settings files, so `MAVEN_ARGS` gives it a global settings file for the command, in place of the Maven installation's `conf/settings.xml`; user settings a command writes to `~/.m2/settings.xml` in the run's home still apply. Use Maven 3.9.13 or later: earlier versions drop the proxy credential on parallel downloads. Gradle runs without its daemon, because a command may not leave processes running. On macOS Gradle can't run in a shell at all: it talks to its own processes over local network ports, which the sandbox refuses. Building the agent needs JDK 9 or later; a JDK without `javac`, or an older one, gets no agent, and the Tools page says so.

Set `provider.sandbox.toolchain_roots` to a list of absolute directories to add folders that are not on Kingdom's `PATH`. Kingdom shares each read-only and puts the directory's `bin` subdirectory and the directory itself first on the shell's `PATH`. On Windows these are the only extra folders. The daemon accepts the same setting through the repeatable `--shell-toolchain-root` flag.

```yaml
provider:
  engine: opencode
  sandbox:
    toolchain_roots:
      - /opt/toolchains/go
```

### Internet Access and Allowed Hosts

Each run has an Internet Access level, chosen when it's created, and each planner chat has one, set beside its model and read at each page call: `full` (the default) reaches every public host, `limited` reaches the package registries of the supported toolchains and the Allowed Hosts, and `off` reaches nothing. The registries are the Go module proxy, checksum database and the Cloud Storage host that serves large modules, npm, PyPI, crates.io, Rust toolchain downloads, Maven Central and the Gradle plugin portal. Kingdom's own install step, the live preview's `setup`, reaches what the run's commands reach, and the registries under `off`.

Under `limited` and `full`, agents can also search the web. Searches go from Kingdom's OpenCode server straight to Parallel's free search service, which needs no key or account, so Allowed Hosts don't apply to them; under `off` agents get no search. A planner chat's search follows its level from its next turn, while its pages follow it at once.

Allowed Hosts, in Settings › Network, are shared by every run. They are how a command reaches something that isn't public: an app on this machine, written as `localhost` with its port, or a host on your network, such as `wiki.internal` or `192.168.1.20:8080`. An entry without a port allows every port of that host. Public entries matter only under `limited`, since `full` already reaches them. Under every level, nothing reaches Kingdom's own API port or link-local addresses, where cloud metadata services live. A host on a private network is reached only when it's listed, and a name that resolves to this machine only when its entry names the port.

An app on this machine is reached directly, so any protocol works, such as Postgres on `localhost:5432`; its port must be 1024 or higher. On Windows, commands reach it through the proxy, so only HTTP and HTTPS work. Everything else goes through the command's proxy, which carries HTTP and HTTPS, and other protocols that tunnel through `CONNECT`, to any port. The proxy resolves each host itself and checks every address it connects to. A refused request gets a 403 that says why, and the command's output ends with one line per host Kingdom refused. Activity lists the hosts each command reached or was refused, with Add to Allowed Hosts for a refused host an entry would allow. A command on macOS or Linux that connects to an unlisted port on this machine is refused by the sandbox itself, before the proxy sees it, so that attempt isn't listed.

Under `limited`, a package registry is reached only by TLS that names it, so the shared front end it sits behind can't carry a request for another site. A listed host carries any protocol, so list only hosts whose front end you trust: a shared front end, such as a CDN, serves its other sites to a plain request.

Shells find the proxy in `HTTP_PROXY`, `HTTPS_PROXY` and their lower-case names, whose URL carries a credential, and `NO_PROXY` keeps loopback direct. A tool must send that credential, or the proxy answers 407. npm 10 and later send it. npm 9 does not, so `npm ci` fails with E407.

### Unsupported OpenCode Changes

Kingdom runs its own OpenCode server beside any OpenCode you use yourself, but both use your OpenCode data directory and database, which holds your logins. Sessions Kingdom creates appear there until Kingdom can no longer continue them, then Kingdom deletes them. The sessions of a failed or cancelled run stay while it can be resumed. The first cleanup after an upgrade removes older sessions gradually, over a few minutes. Do not edit, delete, or continue those sessions, and do not change Kingdom's temporary agent profiles, from OpenCode's own interface or API: Kingdom proves what each request did from the events of its own session, and an outside change makes that proof impossible. OpenCode's system-managed and organization configuration still load in Kingdom's server and take precedence; one that adds plugins, changes tool behavior, or enables automatic formatting is unsupported. While several OpenCode servers write to the database at once, an agent's tool call can rarely fail with "database is locked"; the agent sees the error and carries on.

### Restarts

Restarting Kingdom stops its OpenCode server and every step that was running. [When Kingdom restarts](how-runs-work.md#when-kingdom-restarts) explains what happens to those runs and how to continue them.

### GitHub App identifiers

`github.shared_app.slug` and `github.shared_app.client_id` identify the public App used by Kingdom's shared setup. `kd init` fills in Kingdom's official App. To turn off shared setup, leave both values blank. Set both or leave both blank; setting only one prevents startup.

Do not put secrets in this file. GitHub private keys, OAuth tokens, installation tokens, and the local operator token are stored under `.kingdom/secrets/`. The database stores opaque credential handles.

`kd init` adds a `.gitignore` inside `.kingdom/`, so Git ignores the whole folder and your secrets, database, and logs stay out of your repository. Leave that file in place.

## Related Guides

For commands and the operator workflow, see the [README](../README.md). For GitHub setup and credential handling, see the [GitHub connections guide](github-connections-runbook.md). The [system architecture](system-architecture.md) explains behavior that configuration does not change.

Implementation defaults and validation live in `internal/cli/install_mode.go`.
