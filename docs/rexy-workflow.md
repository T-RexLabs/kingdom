# Rexy Workflow Preview

Rexy is an explicit opt-in for fresh Kingdom projects. The default `kd init` still configures OpenCode. `make install` installs `kd` with its web UI; it does not install either provider.

## Managed Sessions

Use a trusted absolute path to a Rexy server that supports `managed.initialize` version 1. The original 0.2.0 terminal release does not provide this mode. Check `rexy-server managed --help`. Leave the project directory free of credentials. For a saved ChatGPT account, run these commands in a new project.

```sh
kd init --provider-engine rexy --rexy-provider chatgpt \
  --rexy-account default --rexy-binary-path /absolute/path/to/rexy-server \
  --rexy-model gpt-6-luna --rexy-effort medium
kd summon
```

For the OpenAI API, set `OPENAI_API_KEY` in the environment of `kd summon`. Select `--rexy-provider openai` and omit `--rexy-account`. The project saves the provider, account label, server path, model and effort. Startup verifies the catalog. The picker shows only the configured model. Choose a model and effort available to that connection. A failed connection never selects a different provider.

Kingdom starts one private stdio server per running project. It stores the managed history in the user configuration directory under `kingdom/managed`, outside the project. Protect this directory as carefully as the project. It includes prompts, model output and tool results. The server has access to the selected credential. Only configure a trusted executable.

Managed planning has the same read-only tool set as OpenCode planning: `read` for UTF-8 files, `glob` for matching paths and `grep` for text search. It cannot edit files or run shell commands. Workflow roles can also receive `edit` for a bounded create or a unique text replacement and `shell` for a guarded foreground command. The existing role and path policy still applies. General patches, arbitrary overwrites and creation of parent directories are outside this tool set.

If the process stops, restart `kd summon` with the same project, account and server. Use Resume only when Kingdom offers the matching checkpoint. A changed credential, model, effort, system prompt or tool set can prevent continuation. Preserve the database and managed state together. If an effect is uncertain, check the grant, command guardian and workspace before deciding on a new attempt. To roll back, stop new admissions and resolve active requests first. Keep the original binary and state for existing work.

### Installed Verification

The following opt-in test uses a real model, autonomous approvals and a synthetic project in `kd-sandbox/`. It interrupts the test connection after a saved edit, restarts the server and checks the exact continuation, file, command records and authenticated event replay. The project remains available for review. Run it from the Kingdom repository with a selected account. Repeat with `--provider openai` and the API key in the environment.

```sh
python3 scripts/e2e/rexy_managed.py --kd /absolute/path/to/kd \
  --server /absolute/path/to/rexy-server --provider chatgpt --interrupt-after-edit
```

For deterministic adapter tests, set `KINGDOM_REXY_SERVER` to the absolute server path and run `go test -count=1 -race ./internal/providers/rexy`. The live Go tests also require `KINGDOM_REXY_LIVE`, `KINGDOM_REXY_TEST_MODEL` and an optional `KINGDOM_REXY_TEST_EFFORT`.

## Separate Sidecar Pilot

Configurations without `--rexy-provider` use the earlier sidecar pilot. Do not point that configuration at a managed server or transfer active work between modes.

Build the trusted Rexy sidecar from the Kingdom source tree with a current stable Rust toolchain:

```sh
cargo build --locked --release --manifest-path sidecars/rexy-planner/Cargo.toml
```

In a new project directory, configure the built executable and the raw ID of an OpenAI Responses model available to your API key:

```sh
kd init --provider-engine rexy \
  --rexy-binary-path /absolute/path/to/kingdom/sidecars/rexy-planner/target/release/kingdom-rexy-planner \
  --rexy-model your-openai-responses-model
kd summon
```

Set `HARNESS_OPENAI_API_KEY` in the environment **before** starting `kd summon`, not in the project YAML. The model picker shows the configured model as `openai/<model>`. Rexy does not list account entitlements or accept thinking-effort overrides. Do not enable the separate Rexy advisor pilot in this mode.

Planning is tool-free. Workflow turns can propose only the tools Kingdom exposes for the role and workspace; Kingdom authorizes and executes those tools. Shell execution still requires the native sandbox. Configure only a trusted sidecar executable: the sidecar itself is not sandboxed.

Changing the configured engine does not migrate existing runs. A run owned by an unavailable backend does not fall back to another engine.

Resume is available only when Kingdom has saved a verified checkpoint for the attempt. Rexy continues from a completed tool turn with the matching workspace snapshot and original model and tool configuration. Previously settled calls are part of the conversation history; they are not executed again. An accepted but incomplete turn invalidates the earlier transcript. If Kingdom cannot establish an exact checkpoint, it does not turn Resume into a fresh request.
