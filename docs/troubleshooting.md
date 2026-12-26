# Troubleshooting

## `config not found`

Create a workspace config:

```bash
./conclave config init
```

Then provide a provider key:

```bash
export OPENROUTER_API_KEY=...
# or edit the global config / Web UI → Config
# Linux/macOS: ~/.config/conclave/config.yaml
# Windows: %AppData%\conclave\config.yaml
```

## `provider authentication failed`

Check:

- the API key is set before starting Conclave;
- the key belongs to the selected provider;
- the provider base URL is correct;
- the model is enabled under that provider.

The Web UI Config view masks stored keys but can replace or clear them.

## `provider timeout: no response from model`

The provider did not emit a first token within the configured limit or the stream
was idle for too long.

Default limits are now 180 seconds for both cases. Increase them if needed:

```bash
export CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT=300s
export CONCLAVE_LLM_IDLE_TIMEOUT=300s
./conclave serve --addr 127.0.0.1:8787
```

Or set them per profile in **Config → Profiles**:

```yaml
profiles:
  default:
    timeouts:
      first_token: 300s
      idle: 300s
```

Timeout failures are retried once. The worker checkpoint remains on disk, so a
retry can continue from the existing worktree and conversation.

## `web_search` returns key/configuration errors

Configure a search provider in **Config → MCP & search** or in YAML:

```yaml
search:
  provider: tavily
  api_key: ${TAVILY_API_KEY}
```

Supported providers: `tavily`, `brave`, `searxng`, `exa`. SearXNG requires
`base_url` instead of an API key.

If `web_fetch` refuses a local/private URL, that is intentional SSRF
protection. Enable `permissions.allow_private_network: true` only for trusted
local environments.

## MCP server does not appear

- Check the server is enabled.
- For `stdio`, verify the command exists and starts manually.
- For `http`, verify the URL and headers.
- Use **Config → MCP & search** to re-save; open workspaces reload MCP after
  configuration changes.
- `${ENV_VAR}` placeholders in command, environment, headers and URL are
  expanded before launch.

## `workspace is not a git repository`

Older Conclave versions required the workspace root itself to be a repository.

Current behavior supports group workspaces. For each task, Conclave searches:

1. the workspace root;
2. immediate child directories.

For reliable repository selection, set task `component` or `write_scope`:

```text
component: service-api
write_scope:
  - service-api/internal/**
```

Repository short names work; for example `node-go` matches
`liberator-node-go`.

## Tasks stay in Backlog

Backlog tasks created by Conclave are a plan preview. They move to Ready only
after plan approval.

- Open Chat or Board.
- Find **Conclave plan awaiting approval**.
- Click **Approve plan** / **Approve & start**.

If the master is still streaming, approval is disabled and shows
**Master is finishing…**.

## Plan approval is missing after restart

Conclave persists the pending plan in the run record and restores it on startup.
If the plan record is missing, it reconstructs the approval preview from the
backlog tasks belonging to that run.

If the plan still cannot be restored, ask the master to submit the plan again,
but first avoid creating duplicate backlog tasks manually.

## Pause produces `context canceled`

Expected cancellation events are now treated as `agent.cancelled` and should not
appear as **Request failed**.

If an old error remains visible, dismiss it or reload the page. The server clears
the error on a paused/cancelled run phase.

## Board is empty after moving or copying the workspace

Conclave does not link old project history by path alone when the workspace is
on a new path and has no matching `origin`. A banner says **Project history
needs confirmation**. Open **Review projects** in Web or run `/link` in TUI,
check the stored project paths/origins/task count, then choose **Link this
folder** (`/link <project-id>`) or **Start a new project here** (`/link new`).
The old project ID and task history are kept when linked.

If an old paused run or task checkpoint points to the previous location,
Conclave rejects resuming it (`stale_paths` or an ignored checkpoint) and never
runs commands or Git operations through the old absolute path. Saved
conversations remain visible in History.

## Paused tasks restart from scratch

A paused worker should preserve:

```text
.conclave/board/<repo>/<task>-a<N>/
.conclave/board/<repo>/<task>.resume.json
```

Check that these exist. The checkpoint stores the branch, base commit and full
message history.

If a task was paused before checkpoint support was added, Conclave falls back to
the newest existing worktree and asks the model to continue from its current
state.

If both the worktree and checkpoint are removed, the task cannot resume and will
start a new attempt.

## Child task context

A decomposed child task includes the parent title/description, requirements,
constraints, verification, out-of-scope fields, acceptance references, reason
and handoff. Tool logs and reasoning are intentionally not copied.

If the parent had uncommitted changes, decomposition creates a snapshot commit
and children use it as their base when the target repository contains it.

## Task is Blocked by a dependency

This is expected: the task has unfinished dependencies. Open the **Blocked by**
link on the card/detail to jump to the blocking task or question.

When all blockers are resolved the task returns to Ready automatically. If a
dependency task is deleted or never completed, edit the task dependencies and
save it again.

## `agent exceeded maximum steps`

Conclave batches independent read-only tool calls when the model sends them in
one assistant turn. Read-only shell commands and web search/fetch calls are
eligible for parallel execution.

If a task still hits `maximum steps`, inspect its execution logs:

- many one-call turns mean the model is not batching;
- parallelizable shell commands can be classified as read-only by the runtime;
- `MaxSteps` can be increased per profile in Config → Profiles.

A retried task resumes from its checkpoint with a fresh step budget.

## Review tasks do not move to Done

The Conclave master performs review, not the human. If a review run failed
before the master could decide results, the run stays `failed` and tasks remain
in Review.

Open the Team conversation and click **Retry review**. Conclave resumes review,
keeps tasks owned by the current run, adopts orphan review tasks only through
the explicit recovery action, and shows them to the coordinator. The coordinator
then calls `review_results` with approve/reject decisions.

If the run failed with provider authentication or a key-limit error, fix the
provider key first.

## Tasks accumulate and none reach Done

- Workers no longer create tasks directly; they only record `suggest_task`
  suggestions.
- The master reviews result versions and approves or rejects them.
- A new Conclave task pool closes previous Review tasks before dispatching only
  the new pending tasks.
- If the run failed before master review, fix the run error (for example provider
  auth) and retry the review.

Check **Result** on review tasks and the Conclave run phase.

## Task shows a FAILED badge

After three automatic retry attempts the task returns to **Backlog** with a
small **FAILED** badge. Its worktree and conversation checkpoint remain on disk.

Move the task to **Ready** when you want to resume. The next attempt continues
from the checkpoint instead of starting over.

**Blocked** is reserved for questions, dependencies or other cases that require
human/external input.

## Queue does not claim a task

Only **Ready** tasks are claimable. Check:

- task status is Ready;
- complexity matches a worker range;
- worker has a free instance;
- profile/provider concurrency limits are not exhausted;
- dependencies are Done;
- the queue is running.

## Queue is waiting or a Team run paused with a model error

`GET /api/board` includes queue `waiting`, `last_error`, `providers` and
`since`. A missing or invalid model is reported before a task attempt is
claimed, so the attempt count does not grow. Fix the model/profile in Settings
and press **Resume run** (or **Start queue**); the old error remains in the
conversation history but no longer blocks the next turn. A second **Start
queue** or **Resume run** while the same watcher is active is treated as an
already-running no-op rather than an error.

After a server restart an active Team run is reconciled automatically once:
recovered ready tasks continue without another POST. An intentionally paused
run stays paused until you press **Resume run**.

## Cannot delete a task

Tasks in `claimed` or `in_progress` cannot be deleted. Stop the queue or wait for
the attempt to finish/cancel, then delete the task.

## Cannot switch or delete a session

Session operations are blocked while an agent or Conclave run is active. Stop or
pause the run first.

Deleting the active session creates a new empty session.

## Workspace Remove from list (legacy Forget) returns `409`

The workspace still has an active agent or queue. Pause the queue and stop
running tasks before forgetting it.

## Web UI disconnects

The frontend reconnects its workspace and global WebSockets automatically.
After reconnect it reloads authoritative state from the server.

If the server process was terminated:

1. restart it;
2. reload the browser;
3. if a run was active, use **Resume run** or retry the interrupted task.

## Apply is blocked

Run **Preview & apply** in Web (or `/apply` in TUI) to see the reason. Common
states:

- `dirty_worktree`: commit or stash your changes; apply never overwrites them.
- `wrong_branch`: return to the run's target branch.
- `needs_reverification`: the target or integration SHA changed after
  verification; click **Reverify merged result** (web) or run `/apply reverify`.
- `merge_conflict`: the preview lists conflicting files; resolve them outside
  the apply dialog and prepare a new result.
- `unverified` / `skipped`: no deterministic recipe passed; confirm explicitly
  if you accept that risk. An external merge already present in Git is shown as
  `applied externally` and repeating apply is safe.

## Board state needs inspection

Board transitions and attempt finalization are transactional. If a previous
process stopped during a Git commit, recovery checks the worktree branch, parent
SHA and `Conclave-Attempt` trailer before publishing `review`; an unrelated or
moved HEAD is moved to `blocked` with the worktree path instead of being
retried. Inspect and repair that worktree manually before moving the task.

To report inconsistent legacy records without changing the database:

```bash
conclave board audit
```

After a backup, apply the confirmed migration and recovery (stale pending
results are closed, never approved):

```bash
conclave board audit --repair
```

Unowned Review tasks from older workers are never adopted implicitly. Attach
only unowned Review tasks to a specific run explicitly:

```bash
conclave board adopt <run_id>
```

Cancellation through `/api/board/transition` accepts an optional `reason`.
A cancelled task without a reason or a completed replacement keeps `finish_run`
blocked so a required task cannot disappear silently.

## Server was terminated externally

`zsh: terminated ./conclave serve` means the process received `SIGTERM`; it is
not a Go panic. This commonly happens when a build/deploy script kills the
process. Conclave now shuts down gracefully on `SIGINT`/`SIGTERM`, but active
agents are still interrupted.

For a persistent server, run it detached:

```bash
setsid nohup ./conclave serve --addr 127.0.0.1:8787 \
  >/tmp/conclave.log 2>&1 < /dev/null &
```

## Application data

Workspace data:

```text
<workspace>/.conclave/
```

Global config:

```text
Linux/macOS: ~/.config/conclave/config.yaml
Windows:     %AppData%\conclave\config.yaml
```

Global CLI session database (used by `conclave sessions`):

```text
Linux/macOS: ~/.local/share/conclave/conclave.db
Windows:     %LocalAppData%\conclave\conclave.db
```

Remove a workspace's `.conclave/` manually if you want to reset it. Forget only
removes the registry entry.
