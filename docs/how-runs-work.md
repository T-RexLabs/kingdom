# How Runs Work

Kingdom gives a request a clear path through the crew and keeps the decisions, attempts, and results together. You can start in Planning or create a Work Order right away.

## Choose where to start

### Shape a task in Planning

Use the Planning workspace to work through a task, add project context, and shape a plan. When it is ready, issue a Work Order from that plan. You can also keep a planning session open without starting a run.

Ask the planner to show you something, such as a mockup, and it publishes a showcase: a page that opens in the **Preview** pane beside the conversation, with a card under the reply that published it. Asking for a change publishes a new version, which the pane follows unless you picked an older one. A Work Order you issue from the session keeps the newest version of each of its showcases, and every run of it starts with them, so the crew builds toward the mockup you agreed on even if you delete the session. The crew is told which showcases the run has, and its next publish of one adds a version.

### Create a Work Order

Create a Work Order directly when you already know what needs doing. Planning is optional. The default workflow still gives the request planning and approval steps before implementation.

Before each run, choose a global model. Kingdom uses your OpenCode setup to list and run models. You can choose separate models for individual roles when you need to.

## Follow the work

Open **Runs** to see current and finished work. A run keeps the workflow, execution activity, results, and approval state in one place.

Workspace preparation appears before provider work begins and remains visible after reopening a run. Agent Activity provides scrollable conversation history, captured instructions rendered as Markdown, and an attempt selector when earlier attempts exist. Showcases the plan author or builder publish open in the **Preview** pane beside the run, with a card under the attempt that published each one. **View Plan** shows the plan in the page, next to the pane, so a plan's showcase is read beside it. Review and validation outcomes that request another pass are labeled **Rework Requested**, while execution errors remain **Failed**.

The default workflow, `work-order-v1`, usually moves through these stages:

In this workflow, separate advisor roles consider the request before a planner role drafts the run’s plan. This is different from the Planning workspace above.

| Stage | What happens |
| --- | --- |
| Planning | Advisors look at the request from different angles. The planner turns their input into a plan. |
| Plan decision | Kingdom approves the plan automatically or waits for you, based on the approval setting. |
| Build | The builder works in the run’s project workspace. |
| Review | The reviewer checks the changes and the UX reviewer uses the result as the people it is for would. They review together, and either can ask for another pass; the builder gets both answers at once. |
| Validate | The quality and security validators check the result. |
| Open Items | Turns what the steps left for a person into one list you can act on. |
| Final decision | Kingdom closes the run automatically or waits for your decision. |

Some steps record a decision or hand the work to the next role. They do not call an LLM. The workflow definition lists every role and step.

## The crew

Each role has one job, and Kingdom limits what it may do: only the builder changes the project's files, the builder and the validators run commands in Kingdom's sandbox, the other agents only read, and what they reach on the network follows the run's [Internet Access](config-reference.md#internet-access-and-allowed-hosts).

| Role | What it does |
| --- | --- |
| `operator` | You. You issue Work Orders and, with manual approvals on, approve the plan and the finished work. |
| `governance` | Approves the plan, asks for rework when needed, and closes the Work Order. |
| `coordinator` | Combines the advisors' input, settles open questions, gives the next roles clear direction, and writes the run's Open Items. |
| `plan-author` | Turns the Work Order into a plan the builder can follow, broken into steps, and updates it during rework. |
| `architecture-advisor` | Checks that the request fits the existing design and the way the project already works. |
| `risk-advisor` | Looks at security, trust boundaries, and what could break if something goes wrong. |
| `systems-advisor` | Looks at performance, scale, resource use, and maintainability. |
| `usability-advisor` | Looks at how easy the result will be to use, run, and support. |
| `builder` | Makes the changes the approved plan describes. |
| `reviewer` | Reads the builder's changes and checks them against the Work Order and the plan. |
| `ux-reviewer` | Uses the result as the people it is for would, and checks how it looks and feels. |
| `qa-validator` | Checks that the result works and that tests cover what was asked. |
| `security-validator` | Checks the result for security problems. |

## Decide how much to oversee

With `governance.autonomous_approvals: true`, Kingdom approves the plan and final result automatically. Set it to `false` to pause at both gates so you can approve or ask for changes.

Some things only a person can settle, such as a sign-off or a decision the Work Order leaves to someone outside the run. The plan and the validators list these as **Open Items**, and the Open Items step turns them into one short list of actions with the concrete values involved. The review sets such things aside too, so they are never a reason to send the work back. The run page shows them under **Open Items**, and the runs list marks runs that have them. Select **Discuss in Planning** on an item to work through it in a new planning session that knows the run's Work Order and the item, and issue a follow-up Work Order from there; afterwards the item offers **Continue in Planning**. Open Items never block a run or send it back. When no step raised one, the Open Items step doesn't run; if it fails, the run carries on and the page shows each item as its step raised it.

Plan rework returns the work to planning. Review and validation can each send the work back to the builder for another round. The builder gets the findings that sent it back, plus those of up to three rounds before, so it keeps the fixes earlier rounds asked for. In a later round each check gets what it asked for in up to three rounds before and the builder's report, checks those first, and sends the work back for something new only when the rework broke or introduced it or a requirement is still not met, reporting other new observations as findings, so rounds settle instead of starting over. Each check sees only its own findings and still judges the work on its own.

Under **Review Options** on a Work Order:

* **Reviews** and **Validations** switch each check on or off. A switched-off check isn't part of the run.
* **Review Rounds** and **Validation Rounds** limit how often each check can send the work back. The default is 5; a workflow can set its own.
* **When Rounds Run Out** decides what happens once a check has used its last round. The builder always acts on that round's findings first.
  * **Pass and Continue** (the default): the check isn't run again for the rest of the run. Its step shows **Not Rerun** with the last response the builder worked on, because the changes made after it haven't been checked.
  * **Stop and Ask Me**: the run pauses at that check, which shows **Waiting for You**, and shows its last findings. Choose **Continue Without Review** (or Validation) to carry on as Pass and Continue would; your choice covers that check for the rest of the run, and the run shows **Continued Without Review**. Choose **One More Round** to run the check again: if it still wants changes, the builder works on them and you're asked again. **Stop Run** cancels the run. This choice applies whatever the approval setting, and the run shows under **Needs Your Decision** on the Overview. From the command line, answer with `kd approvals round-decide`.
  * **Keep Going Until Approved**: there is no limit, and the check runs until it approves. This can use many more tokens.

## See what changed

The builder’s saved changes appear as artifacts and, depending on `publish.mode`, may also be written to the project or a managed worktree. Kingdom compares work with a saved baseline. If a file changed outside the run, Kingdom leaves that version in place and records a conflict.

Only successful builder work contributes the current deliverable set. It includes every project file the builder creates, edits, or deletes, whatever the file is called. Folders for tools and generated files such as `.git`, `.tmp`, and `node_modules` are not part of the project files. On macOS and Linux, symbolic links are: Kingdom keeps and publishes where a link points and never follows it. An `AGENTS.md` or ignore file that links to a place outside the project is left out, because agents can't use it. On Windows, all links are left out. Earlier and failed attempts stay available as evidence. Other roles leave response records in `kingdom-artifacts/` rather than project file changes.

With `publish.mode: direct`, Kingdom works against the project and publishes changes into its configured root. With `publish.mode: git_worktree`, it creates a separate worktree for the run and publishes there. The exact snapshot rules are in the [architecture guide](system-architecture.md).

## When a run stops

Kingdom retries some failures on its own. [`policies/retry_policy.yaml`](../policies/retry_policy.yaml) lists which ones, and the run's activity shows each retry and why it happened. Kingdom doesn't retry a Build step that already wrote a file or ran a command, because doing it again could repeat that change. Reading files and writing a reply change nothing, so they don't stop a retry, and neither does anything a Review or validation step does in its private copy, which is thrown away. When Kingdom holds back for this reason, the step shows as **Step Failed** and says why. Resume continues from the step's work; Rerun starts it over.

When a run fails or you cancel it, you choose what happens next:

| Action | Use it when |
| --- | --- |
| **Resume** | You want the stopped steps to carry on where they left off. |
| **Rerun** | You want to start over from a step with a clean copy of your project. |
| **Try Stopping Again** | A step is paused because it stopped responding and hasn't fully stopped yet. |

Resume and Rerun wait until everything from the earlier attempt has stopped before they start new work. From the command line, use `kd run resume` or `kd node rerun-from`.

### Resume

Resume picks up each stopped step from a checkpoint: its conversation with the model so far and the files it had changed. Kingdom saves the checkpoint when the step stops. Steps that had already finished, and their approvals, are kept.

The resumed step's files are treated like any new work. Kingdom compares them with your project's last trusted state, and they go through review and validation as usual. A shell command that was cut off is not run again.

Resume is unavailable, with the reason shown, when a stopped step has no checkpoint. That happens when the step never started, when Kingdom ran it itself rather than a model, when it was a review or validation step, or when the run is older than Resume. Use Rerun instead. Kingdom never switches to Rerun for you.

If you edited the project after the checkpoint was saved, Resume refuses to start so it doesn't overwrite your edits. Undo the edits and choose **Resume** again.

### Rerun

Rerun starts a step over from your project's last trusted state, and every step after it runs again too. Kingdom picks the earliest stopped step when there is one clear choice. If the run stopped in several parallel branches, you pick the step.

### When Kingdom restarts

Stopping or restarting Kingdom, or a crash, interrupts every step that was running. Once Kingdom has confirmed the old processes are gone, it continues each interrupted step on its own and the run keeps going:

* A Build step resumes from its checkpoint, shown as **Resume After Restart**. If it can't resume but hadn't written or run anything yet, it starts again instead.
* A step that changes no files, such as an advisor, Review or validation step, runs again from the start, shown as **Rerun After Restart**.

Kingdom never sends the same model request twice, and a shell command that was cut off is not run again. It continues a step only once in a row. If the continued step is interrupted again, or a Build step that already changed something can't resume, the step fails with the reason "Kingdom stopped while this step was running." and the run offers Resume and Rerun like any other failed run.

### Paused and blocked steps

Sometimes a step stops responding, for example when the model goes quiet or a shell command hangs. Kingdom then stops the step, but it won't start anything new until it knows the step has fully stopped. Otherwise the old step and the new one could both change your project at the same time.

While Kingdom waits, the step shows as **Step Paused**. Kingdom keeps checking on its own. If one stays paused, select **Try Stopping Again** to have Kingdom send the stop request once more. It doesn't skip any checks; it just asks again.

If Kingdom can't tell what a step left running, the run shows **Recovery Blocked** with the reason. Kingdom never guesses what an unfinished change or command did, so it keeps the run blocked until it knows.

### Other messages

* **`provider_protocol_error`** means Kingdom couldn't verify a reply from OpenCode, so the step failed. It isn't a sign-in or usage problem, and Kingdom doesn't retry it on its own. The rejected reply is kept in the step's details so you can see what went wrong before you resume or rerun.
* **Content Policy** (`llm_content_filtered`) means the model provider rejected a prompt under its content policy. Providers sometimes reject a prompt they accept when it's sent again, so Kingdom retries the step once on its own unless it is a Build step that had already changed files or run commands. If the retry is rejected too, the step shows **Blocked by Content Policy** with the provider's message. Rerun the step; a run's model and Work Order can't change once it starts, so if the provider keeps rejecting it, start a new run with a reworded Work Order or another model.
* **Sign-In Required** (`llm_authentication_failed`) means the provider sign-in has expired or is missing. Sign in again in OpenCode, then resume or rerun the step.
* **Retry Resume** and **Retry Rerun** appear when Kingdom couldn't confirm that your last request went through. They send the same request again, so the work can't start twice. On the command line, `kd` reports `idempotency_pending`; run the same command again with the `--idempotency-key` it printed.
* Losing the browser connection doesn't stop a run. Reconnect and check the run before you start anything new.
* Older runs may show **Retry** in their history. Resume and Rerun have replaced it.

## Other ways to operate

Use the web app for the full workflow. Use `kd help` for the current CLI commands and `kd help <command>` for their options. The [OpenAPI contract](../contracts/openapi/openapi.yaml) defines the API.

For setup and access, see [GitHub Connections](github-connections-runbook.md). For local development, see [Local Setup and Verification](local-setup-and-verification.md).
