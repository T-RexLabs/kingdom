# Local Setup and Verification

Use this guide when changing Kingdom itself. If you only want to run it on a project, start with the [root README](../README.md).

## Install the tools

Kingdom pins Go in `go.mod`, and Node (`devEngines.runtime`) and pnpm (`packageManager`) in `web/package.json`. Install Go and [pnpm](https://pnpm.io/installation) directly, not through Corepack, which before 0.37 can't run pnpm 12. pnpm switches to the pinned pnpm version and downloads the pinned Node, which runs the web app's scripts. `make tool-versions` prints the versions in use. You also need OpenCode V2 installed and signed in to the providers you plan to use.

From the repository root, run:

```bash
make install
export PATH="$PATH:$(go env GOPATH)/bin"
```

The command installs and builds the web app with the pinned pnpm, then installs `kd`. It does not change your shell settings, so add the Go bin folder to your PATH again in a new terminal if needed.

On Linux, stop any running Kingdom instance with its installed version before replacing the binary. An existing process recorded with the previous identity format can remain unverified until it stops.

## Check your changes

`make help` lists the supported targets. The main checks are:

| Command | What it checks |
| --- | --- |
| `make verify` | Go and web checks, race checks, vet for macOS, Linux and Windows, Go formatting (`make fmt-check`), tidy `go.mod` (`make tidy-check`), coverage, generated contracts, and the scripts' checks. The Go checks include the stock OpenCode tests, which run Kingdom's plugin in a real OpenCode server. |
| `make test-web` | Web app unit tests. |
| `make lint-web` | Web app lint rules. |
| `make contracts-check` | Generated API types and theme contracts. |
| `make test-sandbox` | Shell sandbox tests for this operating system. On Linux and Windows, it fails if native isolation is unavailable. `make test SANDBOX=1` runs them with the other Go tests and also requires native isolation for the preview tests. The [Windows sandbox guide](windows-sandbox.md) covers signed package and live broker checks. |
| `make vulncheck` | Known vulnerabilities in Go modules and the standard library that Kingdom's code reaches. Its result changes when new advisories are published, so it is not part of `make verify`. |
| `make lint-ci` | GitHub workflows (actionlint and zizmor) and shell scripts (ShellCheck). Needs ShellCheck and pipx. |

`make verify` and `make test-sandbox` download the OpenCode release that `make tool-versions` names into `.tmp/opencode/`, once per version, and check its SHA-256 before using it. The first run needs network access. On a platform without a pinned release, the stock tests skip. These commands can take time and may use local dependencies. Choose a check that matches the change, or run `make verify` before sharing a larger change.

## Checks on GitHub

Pull requests get these checks. The CI workflow also runs on each push to `main` and weekly. Its jobs run in parallel and use the same make targets you run locally:

| Check | What runs |
| --- | --- |
| Go Tests (ubuntu-latest) | `make test coverage-core SANDBOX=1` and `make vulncheck`, with Bubblewrap built from its release. |
| Go Tests (macos-latest) | `make test coverage-core SANDBOX=1` and `make vulncheck`. |
| Race Tests (ubuntu-latest) | `make test-race`. The weekly run adds macOS. |
| Web | `make test-web` and `make lint-web`. |
| Lint | `make lint-ci scripts-check`, `make vet fmt-check tidy-check` and `make contracts-check`. |
| Dependency Review | Fails a pull request that adds a dependency with a known vulnerability. |
| Conventional Commits | The PR title follows [Conventional Commits](https://www.conventionalcommits.org/), such as `fix(api): reject empty query values`. |

Each week, Dependabot proposes one grouped pull request each for minor and patch updates to actions, Go modules and web packages, and a separate pull request for each major version. Security updates don't wait, and arrive as one grouped pull request per ecosystem.

## Check an installed runtime

Use this when a change needs a real Kingdom process and browser session. Make a fresh directory under `kd-sandbox/` for every check:

```bash
mkdir -p kd-sandbox/my-runtime-check
cd kd-sandbox/my-runtime-check

kd init
kd summon --port 18080
```

Kingdom uses port 8080 by default, so that port usually belongs to the Kingdom you use day to day. Give every check its own free port, such as `18080`, so it never talks to or changes your own Kingdom. Open the URL printed by Kingdom.

In the browser, open **Planning**, select any model you have access to, and start a planning session or create a Work Order. Follow its run under **Runs** and inspect the workflow, execution, result, and approval state. If manual approvals are on, try both approval gates.

The fresh directory keeps this check separate from the repository and from your other projects. When you are done, stop Kingdom in that directory with `kd summon stop`. Do not use `kd clean` unless you intend to remove that directory’s entire `.kingdom/` state.

## Run the web app while developing

`make dev-web` starts Vite at `http://127.0.0.1:5173` with live reload. It sends API requests to the Kingdom on the default port, 8080, so start one with `kd summon` first. This is for working on the web app. To check a change the way users will see it, use a sandbox on its own port as described above.

Kingdom serves the built web app from the Go process. Rebuild it with `make install` when you need to check the embedded version.

## Useful boundaries

`kd init` creates a local `.kingdom/` directory with config and runtime state.

The installed runtime listens on loopback. A port flag changes the local port for that process. It does not enable remote access.

Configuration lives in `.kingdom/config.yaml`. The [Config Reference](config-reference.md) explains its fields. The [System Architecture](system-architecture.md) explains runtime boundaries and recovery.
