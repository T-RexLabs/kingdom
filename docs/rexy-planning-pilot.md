# Rexy Planning Pilot

Rexy is an opt-in alternative for interactive planning. OpenCode remains the default and is still required for model discovery and workflow execution outside the consultation pilot below.

1. Build the sidecar from the Kingdom source tree with a current stable Rust toolchain:

   ```sh
   cargo build --locked --release --manifest-path sidecars/rexy-planner/Cargo.toml
   ```

2. After `kd init`, add this top-level section to `.kingdom/config.yaml`. Leave `provider.engine` set to `opencode`.

   ```yaml
   rexy_planner:
     binary_path: /absolute/path/to/kingdom/sidecars/rexy-planner/target/release/kingdom-rexy-planner
     model: gpt-5.4
   ```

   Use an OpenAI Responses model ID available to your API key. The server fixes the planning model for all sessions while the pilot is active. The existing model picker uses the OpenCode catalog; its initial selection does not change the Rexy model, and subsequent model or thinking-effort overrides are rejected.

3. Set `HARNESS_OPENAI_API_KEY` in the environment that starts `kd summon`, then open a planning session. Do not put the key in the YAML file.

Each turn starts a fresh process and sends the pinned planning instructions, canonical conversation history, and attached planning context to the OpenAI Responses API. The sidecar exposes no model tools, including workspace reads, writes, or shell. Configure only a trusted binary: the sidecar process itself is not an OS sandbox. Kingdom cancels the local process, not a remote Rexy session.

Changing `rexy_planner` and restarting `kd summon` changes the backend for **new** planning sessions. Existing sessions remain readable, but new turns require the backend that owns the session. To return to OpenCode, remove `rexy_planner`, restart `kd summon`, and start a new session or resume an OpenCode-owned one.

For sessions created before backend ownership was recorded, Kingdom uses saved provider bindings to identify Rexy sessions. Sessions with no Rexy bindings are assigned to OpenCode. Sessions with evidence of both backends remain readable but cannot run another turn; start a new session to continue planning.

## Workflow consultation pilot

To opt new workflow runs into Rexy for the response-only `architecture_consultation` node in the bundled work-order workflow, add this independent section to `.kingdom/config.yaml` and restart `kd summon`:

```yaml
rexy_architecture_advisor:
  binary_path: /absolute/path/to/kingdom-rexy-planner
  model: your-openai-responses-model
```

Use the same sidecar build and `HARNESS_OPENAI_API_KEY` as above. Kingdom sends the assembled consultation prompt and instructions to the OpenAI Responses API, not a workspace path or a tool list. The model cannot read files or run commands. As with planning, only configure a trusted executable; it is not OS-sandboxed.

By default, this section opts in only the architecture advisor. To also use Rexy for the bundled risk, systems, and usability advisors, add `all_bundled_consultations: true` under `rexy_architecture_advisor`. These roles are eligible only on nodes resolved as `advisor_consultation`. Other nodes and model discovery still require OpenCode. Each eligible invocation starts fresh. Kingdom can stop and reap the local process, but does not attest to remote cancellation or support exact session resume for Rexy.

Kingdom pins the model and consultation scope on new runs. Changing the scope does not reroute any existing run, including architecture-only runs created before the expansion. A pinned consultation fails rather than falling back to OpenCode if its model is no longer configured. To roll back, remove `rexy_architecture_advisor`, restart, and create a new run. Restore the original model setting if an existing pinned run still needs to dispatch a Rexy consultation.
