# Policy Pack

These files define Kingdom's canonical runtime policy. Which tools each role gets is set by Kingdom itself, and what agents reach on the network is set by each run's Internet Access and the Allowed Hosts in Settings › Network (see `docs/config-reference.md`).

- `retry_policy.yaml`: retry classes, error code mapping, backoff, and escalation.
- `opencode_provider_policy.yaml`: OpenCode provider timeouts, agent mapping, and retry boundaries. Model selection stays per run.
- Agent instructions and mailbox templates live in the embedded catalog under `internal/prompts/catalog/`.

## Editing Principles

- These files are the only copy. They are built into `kd`, and `kd init` writes them into the project's `.kingdom/policies`.
- Keep policy changes aligned across layers. A role or node class change may also require updates to schemas, provider policy role mapping, and tests.
- Remove unsupported policy options instead of leaving inactive configuration behind.

## Which File to Edit

- Edit `retry_policy.yaml` when an error code needs a different retry class, backoff, or escalation path.
- Edit `opencode_provider_policy.yaml` when the first-event, inactivity or cancellation timeouts, or role to agent mappings change.
- Edit `internal/prompts/catalog/` when shipped role instructions, default guidance, planning contracts, node contracts, communication styles, or mailbox templates change.

## Timeout Behavior

A provider request has no total duration limit. It is stopped when it is silent for longer than `timeouts.stream_inactivity_timeout`, or `timeouts.first_event_timeout` before its first event. A shell command in progress is not silence: each command is bounded by its own timeout instead, 2 minutes by default and at most 2 hours.

## Typical Changes

### Remove Old Policy Files

An older project may still have `.kingdom/policies/role_policy.yaml` or `network_policy.yaml`. Kingdom no longer reads them; delete them.

### Adjust Retry Behavior

Map runtime error codes in `retry_policy.yaml` instead of hardcoding retry rules in Go. For example, the current policy maps timeouts to `transient_transport` and invalid output schemas to `non_retryable`:

```yaml
error_code_map:
  timeout: transient_transport
  invalid_output_schema: non_retryable
```

The runtime reads these classes; it should not fork retry semantics in code.

## Validation and Startup Guarantees

Policy loading requirements:

- Reject unknown fields.
- Fail startup when a policy file is invalid.
- Include allow, deny, and failure path tests with policy changes.

A broken policy change should fail during bootstrap or runtime startup, not later on a request path.

## Verification Expectations

- Run targeted Go tests for the layer that consumes the changed policy.
- Run `make install` when a change affects scaffolded runtime assets or the fresh install path.
- Run the relevant contract checks when public contracts or shipped assets change with the policy.
- For operator facing changes, verify a fresh local runtime. From the repository root, run:

  ```bash
  make install
  mkdir -p kd-sandbox/policy-check
  cd kd-sandbox/policy-check
  kd init
  kd summon --port 18081
  ```

  Open the URL reported by Kingdom. Use another available port if 18081 is occupied, and do not use 8080 for evaluation.

Examples:

- Retry policy changes usually need `go test ./internal/core/... ./internal/state ./internal/orchestration`.
- Role communication changes usually need `go test ./internal/bootstrapassets ./internal/core/... ./internal/orchestration` and a fresh `kd init` when scaffolded prompts are affected.
