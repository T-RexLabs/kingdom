# Rexy Planning Pilot

Rexy is an opt-in alternative for interactive planning. OpenCode remains the default and is still used for model discovery and workflow execution.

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
