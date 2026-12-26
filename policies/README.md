# Policy Pack

These files define Kingdom's canonical runtime policy. Execution starts with no permissions, and policies grant only the capabilities required by the runtime contract.

- `role_policy.yaml`: tool, command, and path limits by role.
- `network_policy.yaml`: approved CONNECT hostnames and initial TLS server names for sandboxed shell commands by role and node class.
- `retry_policy.yaml`: retry classes, error code mapping, backoff, and escalation.
- `opencode_provider_policy.yaml`: OpenCode provider timeouts, agent mapping, and retry boundaries. Model selection stays per run.
- Agent instructions and mailbox templates live in the embedded catalog under `internal/prompts/catalog/`.

## Editing Principles

- Start with least privilege. New roles, tools, command classes, paths, and domains should remain denied until the runtime contract requires them.
- These files are the only copy. They are built into `kd`, and `kd init` writes them into the project's `.kingdom/policies`.
- Keep policy changes aligned across layers. A role or node class change may also require updates to schemas, provider policy role mapping, and tests.
- Remove unsupported policy options instead of leaving inactive configuration behind.

## Which File to Edit

- Edit `role_policy.yaml` when a role's allowed tool classes, command classes, path scopes, execution authority, or forbidden command classes change.
- Edit `network_policy.yaml` when a role or node class needs outbound access to a specific domain.
- Edit `retry_policy.yaml` when an error code needs a different retry class, backoff, or escalation path.
- Edit `opencode_provider_policy.yaml` when dispatch timeouts, stream inactivity windows, or role to agent mappings change.
- Edit `internal/prompts/catalog/` when shipped role instructions, default guidance, planning contracts, node contracts, communication styles, or mailbox templates change.

## Timeout Behavior

`timeouts.node_wall_clock` is an activity gated budget for provider backed work order execution nodes. It is not an unconditional kill switch. Exceeding the wall clock budget becomes terminal only after a full `timeouts.stream_inactivity_timeout` without real execution activity or active completion settlement observation. Synthetic runtime polling does not count as real execution activity.

## Typical Changes

### Add a Command or Tool Capability to a Role

If `builder` needs a new command class, extend only that role in `role_policy.yaml` and keep the scope narrow:

```yaml
roles:
  builder:
    allowed_command_classes:
      - git_safe
      - go_toolchain
      - node_toolchain
      - test_runner
```

Do not add the same capability to advisory or governance roles unless the accepted architecture changes.

### Allow Network Access for One Node Class

The shipped policy grants the package registries of the supported toolchains (Go, npm, PyPI, crates.io and Rust toolchains, Maven Central, Gradle plugins) to Build, review and validation steps. They share one list, anchored at the `builder` role's `delegated_execution` override. If a command needs another registry, add its exact hostname there. `storage.googleapis.com` serves every public Cloud Storage bucket, not only Go's archives; drop it for a tighter policy, and large Go modules then fail. GitHub stays blocked, so `uv python install`, a cold `./gradlew` and SDKMAN installs fail; agents use the versions already installed.

```yaml
roles:
  builder:
    node_class_overrides:
      delegated_execution: &registries
        - proxy.golang.org
        - registry.npmjs.org
        - registry.example.com
  qa-validator:
    node_class_overrides:
      validation_gates: *registries
```

Role defaults and the current node class override are combined. Global denials take precedence. Restart Kingdom to load changes.

Replace the old `build` and `dependency_install` keys with the canonical class for the intended step, such as `delegated_execution` for Build or `validation_gates` for validators. Kingdom reports an error for an unknown class at startup, including in an existing operator-edited policy.

The `platform_node_class_overrides` key is gone: the shipped registry grants now apply on every platform. Move any of its entries into `node_class_overrides` and delete the key, or rewrite the policy with `kd init --force`. Kingdom refuses to start while a policy still has it.

A project created before these registries were added keeps its old list, in which large Go modules, PyPI, crates.io and Maven Central are blocked. Copy the shipped list into `.kingdom/policies/network_policy.yaml`, or rewrite the policy with `kd init --force`.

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
- Log policy decisions with their authority and reason.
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

- Role or network policy changes usually need `go test ./internal/core/... ./internal/orchestration ./internal/api`.
- Retry policy changes usually need `go test ./internal/core/... ./internal/state ./internal/orchestration`.
- Role communication changes usually need `go test ./internal/bootstrapassets ./internal/core/... ./internal/orchestration` and a fresh `kd init` when scaffolded prompts are affected.
