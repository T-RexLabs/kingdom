<p align="center">
  <picture>
    <source srcset="web/public/t%2Drex%2Dwhite.svg" media="(prefers&#45;color&#45;scheme: dark)">
    <source srcset="web/public/t%2Drex%2Dblack.svg" media="(prefers&#45;color&#45;scheme: light)">
    <img src="web/public/t%2Drex%2Dblack.svg" alt="Kingdom's crowned Technology Rex" width="220">
  </picture>
</p>

<h1 align="center">Kingdom</h1>

<p align="center">
  <strong>One mission. A whole AI crew. You’re still in command.</strong><br>
  Your own command center for AI work that needs to ship.
</p>

<p align="center">
  <a href="#firstmission">Start Your First Mission</a> ·
  <a href="#watch">See How It Works</a> ·
  <a href="#contribute">Build With Us</a>
</p>

In a world of rising token costs, raising your own Kingdom puts you in charge of the treasury. Kingdom is open source and runs on your hardware by default. Pick your models, hosted or local, choose where your data lives, and keep planning, execution, and audit under your control.

Under the hood, Kingdom is a local web app and command-line tool that runs your LLM crew on your codebase through [OpenCode](https://opencode.ai/docs/). The crew plans the work, builds it, and checks the result. You decide how much of it to approve yourself.

<h2 id="watch">Watch the Work Unfold</h2>

Start in Planning to work through an idea, or create a Work Order when you know what needs doing. A Work Order follows the default path through planning, approval, Build, Review, validation, Open Items, and final decision. Follow the crew, its decisions, and evidence as it goes.

<picture>
  <source srcset="docs/assets/kingdom%2Dworkflow%2Ddark.svg" media="(prefers&#45;color&#45;scheme: dark)">
  <img src="docs/assets/kingdom%2Dworkflow%2Dlight.svg" alt="Diagram: plan with advisors or create a Work Order directly, follow the work through Build, Review, and Validate, then inspect changes, decisions, and evidence." width="960">
</picture>

The current crew includes advisors, a planner, a builder, a reviewer, and validators.

## Why Kingdom?

* **Open source, so you can judge it for yourself.** Inspect the code, adapt Kingdom to your needs, and run it on hardware you control.
* **Make a plan.** Turn a rough idea into a plan the crew can follow.
* **Each role has a clear job. Kingdom enforces it.** Advisors help plan, builders do the work, and reviewers check the result.
* **See what is happening.** Follow the crew, inspect files and past attempts, and keep a record of decisions and results.
* **Choose your models.** Use the models in your OpenCode setup, including hosted models.
* **Choose how much to oversee.** Approve the plan and finished work yourself, or let Kingdom handle both approvals.
* **Make it your own.** Choose a personal theme or create one to share with your team.

<h2 id="firstmission">Start Your First Mission</h2>

You’ll need Go 1.27.0, Node 26.2.0 with Corepack, and [OpenCode](https://opencode.ai/docs/) V2 installed and authenticated for the providers you want to use. `make tool-versions` prints the exact versions Kingdom builds with, and the OpenCode release its tests run against.

Get Kingdom, then build and install the `kd` command:

```bash
git clone https://github.com/T-RexLabs/kingdom.git
cd kingdom
make install
export PATH="$PATH:$(go env GOPATH)/bin"
```

Then move to the project you want Kingdom to work in, initialize it, and start the local runtime:

```bash
cd /path/to/your/project
kd init
kd summon
```

OpenCode is the default for planning and workflow execution. For a new project with a saved ChatGPT account or an OpenAI API key, use [managed Rexy](docs/rexy-workflow.md). The managed mode uses the Rexy server for planning and workflow requests. To try Rexy for planning without changing workflow execution, see the [Rexy planning pilot](docs/rexy-planning-pilot.md).

> [!WARNING]
> Managed shell commands require a native sandbox. OpenCode's file tools are limited to the agent's project folder, and Kingdom approves the plan and finished work by default. See [Shell Sandbox Setup](docs/config-reference.md#shell-sandbox).

Open the local URL printed by Kingdom. In Planning, work through the task and shape a plan, then issue a Work Order. Or create a Work Order directly if you already know what needs doing. Choose a model before each run, even if OpenCode already has a default model set.

If a run fails or you stop it, [When a Run Stops](docs/how%2Druns%2Dwork.md#when-a-run-stops) explains how to pick it back up.

## Make It Yours

Connect GitHub to bring issues into Planning or a new Work Order. Pick a personal theme or create a theme package to share with your team. Keep it calm or let Rexie steal the show.

* [Set Up GitHub Connections](docs/github%2Dconnections%2Drunbook.md)
* [Explore Themes and Appearance](docs/themes.md)

<h2 id="contribute">Build With Us</h2>

Kingdom is built with Go and TypeScript/React. From the repository root:

```bash
make install
export PATH="$PATH:$(go env GOPATH)/bin"
make verify
```

`make verify` runs the main Go and web checks, race tests, vet, coverage, and contract checks. Its Go checks run Kingdom against a real OpenCode server, using the pinned release it downloads. Use `make help` to see the available targets, including the frontend development server.

## For Maintainers

The Go runtime serves the embedded web app and the `kd` command. SQLite stores workflow and audit data. OpenCode runs the model roles. Start here when changing the system:

* [System Architecture](docs/system%2Darchitecture.md): design boundaries and invariants
* [OpenAPI Contract](contracts/openapi/openapi.yaml): HTTP API source of truth
* [Runtime Policies](policies/): retry and provider behavior
* [The Crew](docs/how%2Druns%2Dwork.md#the-crew): what each role does
* [Prompt Authoring](docs/prompt-authoring.md): protected role duties and contracts, editable working guidance, and prompt snapshot rules
* [Seeded Workflows](internal/bootstrapassets/files/workflows/): workflow definitions
* [Local Setup and Verification](docs/local%2Dsetup%2Dand%2Dverification.md): development and verification steps

## Keep Exploring

* Learn how Planning, Work Orders, and Runs fit together: [How Runs Work](docs/how%2Druns%2Dwork.md)
* Configure your local runtime: [Config Reference](docs/config%2Dreference.md)
* Connect a GitHub App: [GitHub Connections](docs/github%2Dconnections%2Drunbook.md)
* Build or verify Kingdom locally: [Local Setup and Verification](docs/local%2Dsetup%2Dand%2Dverification.md)
* Find the rest of the docs: [Docs Guide](docs/README.md)

Use `kd help <command>` to see CLI commands and options. Ready to put the crew to work? [Start your first mission](#firstmission). Rexie’s ready when you are. 🦖

## License

Kingdom's code is released under the [MIT license](LICENSE). The Nautilus theme's artwork and Rexie are licensed
separately under CC BY-NC-ND 4.0: see the [Artwork License](LICENSE-ARTWORK.md).
