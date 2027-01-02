# Prompt Authoring

`internal/prompts/catalog/` is the single source for authored role instructions, default Agent Guidance, node contracts, planning-mode contracts, communication-style framing, and mailbox templates. The Go package embeds these files and validates the catalog against Kingdom's canonical role IDs at startup. Do not keep prompt prose in provider profiles, orchestration literals, a second policy file, or a theme package.

## Source Map

| File | Owns |
| --- | --- |
| `roles.yaml` | Protected role instructions and system-owned mailbox templates |
| `default_guidance.yaml` | Substantive editable working defaults for each role |
| `node_contracts.yaml` | Shared authority/evidence, the resumed-attempt continuation, and node-class planning, workspace, response, and final-check requirements |
| `planning_modes.yaml` | Planning invocation context, shared safety, and the `reply`, `formalize`, and `generate_title` contracts and final checks |
| `communication_styles.yaml` | Built-in Neutral style and protected Communication Style framing |

Kingdom decides what a role may do: the tools each role gets, the command sandbox, and each run's Internet Access. The prompt catalog guides model behavior; it does not grant capabilities or authorize workflow transitions.

## Protected And Editable Content

Protected Role Instructions contain role identity, distinct discipline, and the minimum useful duty that must survive a completely replaced guidance draft. Reviewer and validator role instructions state the exact verdict requirement at the top of the system prompt, and Final Checks repeat it as the last line after context. Node contracts do not restate it, so the format is never buried in the middle of a long prompt. Kingdom Contracts own the accepted requirement, decision, and rework baselines, evidence integrity, what the role can do in its workspace, node obligations, exact response formats, and final checks. Users cannot edit either source in the Agents page.

Protected text must hold for any kind of work, so a role can be retargeted, for example to financial investigations or book writing, by editing its guidance only:

- Use Kingdom's workflow words (work order, plan, implementation, rework, files, Operator) and never a domain's words such as code, tests, caches, or patches.
- Name no role except the human Operator. Workflows differ in which roles run and in what order, so describe an input by what it is ("the counsel you received"), not by who wrote it, and never promise a later step.
- Do not restate what the runtime enforces, such as tool permissions, private workspaces, or protected paths. A rule the runtime enforces becomes at most one line saying what the role can do ("You can read files but cannot run commands").

`TestProtectedTextIsDomainNeutralAndNamesNoOtherRole` and `TestRunContextIsDomainNeutralAndNamesNoOtherRole` check the first two rules.

Working methods belong in Default Agent Guidance: a role's detailed checklist, domain practices such as testing or dependency setup, diagnostic questions, research and test selection, decomposition, emphasis, and optional report organization. Split mixed clauses into their mandatory duty and editable method. Preserve every unique requirement when moving it, and consolidate repeated clauses only when their meaning is retained. Do not protect a working preference merely because it was previously part of a role prompt.

Default Agent Guidance is the substantive, prefilled working guidance shown for a role. User guidance is inserted without a scope wrapper. Conflicting guidance may produce poor model results; runtime permissions, workflow transitions, and response validation remain enforced. A saved role override replaces that guidance for new work; resetting removes the override and restores the catalog default. Communication Style can be selected for the workspace or overridden for one role. It may affect phrasing only. Workspace Custom and role Custom text are stored independently. Style and guidance supplied by a user or theme are inserted as literal text, never evaluated as templates.

Planning sessions use one Plan Author identity with protected invocation context. The same Plan Author Communication Style and Agent Guidance apply to discussion, formalization, title generation, and the run's plan step, so the guidance holds only planning judgment that fits all of them. Conduct for one place, such as when to ask or suggest Generate Plan, how to title a session, or how to answer rework, belongs in that place's protected mode or node contract. The selected mode and exact output contract take precedence over guidance and style.

Only roles that run a model have prompt text and agent settings; `workflow.ProviderBackedRoleIDs` lists them. Operator is the human role. Governance work intake, plan decision, and completion, plus Plan Author execution kickoff, are runtime-owned transitions that Kingdom records without a model, so Operator and Governance have mailbox templates only, and Governance has no agent settings and no model choice when issuing a Work Order. Mailbox templates describe recorded runtime events; they are system-owned and never editable guidance.

## Runtime Composition And Snapshots

For execution, Kingdom resolves the catalog and effective role settings from the run's immutable snapshot. The provider system prompt is composed from Protected Role Instruction, Communication Style, Agent Guidance, and the applicable Kingdom Contract, including the required response format. The contract ends with an Internet Access section that Kingdom writes, not the catalog: the run's or chat's level, what the agent's own browser and commands reach, and the Allowed Hosts when the step or turn starts, so a pinned catalog still tells the truth about access. Assignment, work order, approved plan, upstream guidance, counsel, rework requests, the submitted work, and a review or validation's own earlier answers with the builder's report are streamed as Run Context at their existing workflow stage. Run Context section titles are structure kept in orchestration; any instruction sentence belongs in the catalog. Agent answers forwarded in Run Context lose their verdict line and their `## Open Items` section, because another agent cannot settle what needs a person. The synthesis's Open Items still reach the plan author, who carries them into the plan; the Work Order and Operator feedback reach agents unchanged. Kingdom appends the snapshot-resolved Final Checks after that context as the final section immediately before the provider responds. This keeps the concise checks visible after potentially large run context without making them editable or removing the higher-priority response contract from the system prompt.

For planning, the selected mode contract is composed with the captured Plan Author settings in the system prompt. Transcript and project/external context are streamed at the planning workflow stage, followed by the pinned mode-specific Final Checks as the final section. Reply and regenerate share one contract; formalize and title generation have distinct protected output and reminder lists. Do not put run-node settlement language in planning checks or buffer the full transcript to append them.

Run and planning-session creation persist the effective settings and reference one immutable, content-addressed catalog revision in the same transaction. Retries, resumes, and process restarts load that referenced revision. They must fail clearly if the revision is missing or its digest does not match; they must never substitute the latest embedded catalog. Existing records without a captured snapshot remain explicitly unsnapshotted.

Content changes produce a new catalog digest. Keep `Catalog.Version` aligned with the serialized catalog shape and validation rules. Never update or delete persisted catalog revisions or snapshots.

## Changing The Catalog

1. Inventory every source clause affected and record its protected/default destination or explicit equivalent before editing.
2. Edit the owning YAML file. Preserve each role's unique responsibilities and each node's required protocol.
3. Extend catalog, planning, provider-config, snapshot, or prompt tests to assert the specific clauses and boundaries affected.
4. Regenerate Go and TypeScript OpenAPI types only when the public API contract changes.
5. Run focused Go and web checks, then `make verify` for a full change.
6. When prompt behavior changes, compare a representative before/after provider prompt and confirm role capabilities remain intact.

A resumed attempt sends only new input, because its conversation already holds the original Run Context. That input is the pinned `shared.resume_continuation` section, the saved checkpoint's outcome and time, and the snapshot-resolved Final Checks as the last section. Catalog revisions pinned before this section existed remain valid, but their runs cannot be resumed.

## Inspecting Dispatched Instructions

The Agent Activity Instructions tab shows Kingdom's captured input in two Markdown sections: System Instructions and User Instructions. The system section is the exact invocation-scoped agent prompt, including protected role instructions, communication style, Agent Guidance, and Kingdom Contract. The user section is the complete captured Run Context and Final Checks, exactly as stored. Both prompt channels are published atomically under the attempt's queued lease and verified against their immutable content hashes before the API publishes bytes. Historical attempts never use current settings to rebuild their instructions. OpenCode's own environment and tool prompts are outside Kingdom's visibility.
