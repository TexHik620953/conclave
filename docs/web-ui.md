# Web UI

Start the web server:

```bash
./conclave serve --addr 127.0.0.1:8787
```

Open the printed URL. The server binds to loopback by default and has no
authentication layer.

## Workspace picker

Use **Open folder** to browse the server's filesystem or paste a path.
Press Enter to browse the typed path. **Create folder** makes a new directory
under the selected parent and opens it. An existing name prompts an error.
The picker reads directories only when you open the dialog.

Press `/` to search by name, project key or path. Sort by last opened or
name. Pinned projects appear first; pins are stored in the current browser.
For loaded projects, the counters link directly to pending questions,
running agents and open tasks.

### Remove workspace from list (legacy name: Forget)

**Remove from list** removes the workspace from the registry and closes its runtime
instance. It does **not** delete the workspace directory, conversations, tasks
or `.conclave/` data. Deleting `.conclave/` is always a manual operation.
See [terminology.md](terminology.md) for the mapping between Web labels and TUI
commands.

An active workspace cannot be forgotten until its agents and queue stop.

### Moved or copied workspaces

If a database contains project history but the current folder cannot be matched
by a known path or origin, a warning banner appears and the board stays empty
until you confirm a binding. **Review projects** lists stored projects with
their task count, known paths, origins and IDs. **Link this folder** keeps the
existing project ID and task history; **Start a new project here** leaves old
projects untouched. Queues stay stopped until you start them. Saved
conversations remain available in History.

### Direct links

The home page is `/`. Global settings use `/settings/<tab>`.
Project links start with `/workspaces/<slug>` and support:

- `/chat/<session>` and `/team/<session>` for conversations;
- `/board` and `/board/<task>` for tasks;
- `/questions` and `/questions/<question-set>` for questions;
- `/agents`, `/usage` and `/settings/<tab>`.

Copy the address bar to reopen a detail after a reload. Links resolve
through the server's workspace registry and omit the local folder path.
Older `/w/<id>`, `/conclave/` conversation and `?workspace=` links still work.

To run the browser checks, run `npm ci` and `npm run test:browser` from
`web/` with Go and Chrome installed. Set `CHROME_BIN` to use a specific
Chromium executable. Tests use temporary projects, loopback servers and a
local streaming test provider. No external model credentials are required.

## Top bar

The top bar shows the workspace, section and current conversation. Use
**History** to find earlier conversations, or start a **New chat** or
**New team session**. The sidebar lists the two conversation types:

- **Chat** opens a single coding agent. Set **Act** or **Plan**, the model
  and reasoning effort in the composer.
- **Team** opens a coordinator. Describe a goal, review the proposed tasks,
  then choose **Approve & start** to dispatch workers. **Team settings**
  opens Profiles for coordinator and worker configuration.

For a completed run **Preview & apply** opens the shared apply dialog. It shows
target and integration SHAs, changed files, conflicts, diff, verification
evidence and whether the result was applied. **Reverify merged result** checks
the merge against the current target base. When deterministic checks are not
`passed`, apply requires an explicit **Apply without passed deterministic
checks** confirmation. Conflicts and dirty worktrees cannot be overwritten.

After planning, Team uses the saved run phase to show recovery actions.
A completed run shows accepted and cancelled task counts, the recorded
integration check status and the integration branch when available. Completion
does not imply the branch was applied. Sending another goal after completion,
failure or cancellation starts a new run in the same conversation.

### Workspace profile

Workspace profile selection is persisted in:

```text
<workspace>/.conclave/config.yaml
workspace_profile: default
```

It is used by Chat, Team and Board queue tasks. Switching is blocked while
an agent, team run or queue is active.

## Chat

Press **Enter** to send and **Shift+Enter** for a new line. Type `/` for
commands, **Tab** to complete a selection, or **Esc** to close the menu.
Paths such as `/board/file.go` are sent as text. Responses stream into the
conversation with expandable reasoning, tool results and highlighted code.

### Message actions

- **Revert** removes a prompt and everything after it, then places the prompt
  before any text already in the composer. File changes are unaffected.
- **Fork** copies the conversation through the selected message into a
  separate session. After forking a prompt, select **Generate reply** or
  add more context.
- **Regenerate** replaces the last Chat answer only after a successful
  response. If the provider fails or you stop regeneration, the previous
  answer stays available.
- **Compact** or `/compact` asks for confirmation before replacing the
  conversation with a summary. Fork the last answer first to keep a copy.
  At least four messages are required. An empty summary is rejected.

### Recovery panel

**Stop request** cancels generation. For a new prompt, any partial answer
received so far is saved. **Continue** adds a follow-up instruction after
partial progress. **Retry last turn** requests a new reply using the saved
prompt and completed tool results. The model may request additional tools.
If the provider fails, **Logs** opens server diagnostics.

Chat saves a new prompt before calling the model and checkpoints completed
tool batches during the turn. The final session and usage records are
committed together in `.conclave/conclave.db`. A forced shutdown can lose
streaming text since the last checkpoint. A storage error can leave changes
only in memory; copy important text before leaving the conversation.

## Sessions

Chat and Team each remember the last conversation you opened in the workspace.
Switching between them keeps their transcripts and draft text separate. Unsent
text lives in browser memory. The first message saves a new session to disk.
After a server restart, each section falls back to its most recently updated
saved conversation. Existing `/chat/` and `/conclave/` links remain valid.

**History** filters conversations by **All**, **Chat** or **Team**. Older
sessions with both transcripts appear as two **Linked** entries. They share
one storage record, so the drawer disables independent rename and deletion.

Choose **Send to Team** on a Chat prompt or answer to copy just that message
into an editable team draft. Review it before sending. **Open source chat**
returns to the original conversation.

All clients share one active conversation per workspace. Wait for the agent
to finish or pause a running team before switching conversations.
If another tab changes the conversation, reload or reopen the intended chat
before retrying an action. The legacy global database is imported once per
source and workspace; existing local conversations take precedence.

## Board

The board is shared across all sessions in the workspace.

Columns:

```text
Backlog · Ready · In Progress · Needs Planning · Review · Blocked · Done
```

Card information includes task ID, priority, complexity, labels, worker and
branch/commit where available.

The counters above the board are filters: **Active**, **Needs attention**,
**Done** and **Cancelled**. A run filter narrows the board to one Team run or
manual tasks. Both are stored in the URL (`?filter=…&run=…`) and restored by
Back and reload. When active columns are empty, the board opens on the latest
results. Switch between **Kanban** and **List** layout from the header; the
card **Actions** menu offers only transitions returned by the API for the
current task revision. A stale action receives `409`, refreshes the board and
shows an explanation.

**Start queue** shows the number of Ready tasks in its label and explains why
no task can be started when the count is zero.

### Task detail

Task detail contains:

- overview and acceptance criteria;
- dependencies and write scope;
- execution attempts and logs;
- comments and activity;
- branch and commit;
- edit, retry, review and delete actions.

Tasks that are `claimed` or `in_progress` cannot be deleted. Deletion lives in
the **More task actions** menu and opens a separate confirmation dialog; Task
files and commits remain in Git. The detail header shows outcome, attempts,
verification, commit and a link to the result tab. Replaced and cancelled tasks
link to each other, and the cancellation reason stays in the history.

Board dialogs trap Tab/Shift+Tab, make the background inert, close the topmost
dialog on Escape and restore focus to the opener or the board heading. Server
logs use the same dialog behavior.

### Dependency blockers

A Ready task whose dependencies are not Done is automatically moved to
**Blocked**. The task card and detail panel show a clickable **Blocked by** link:

- a task link opens that task on the Board;
- a question link opens the Questions view and expands that question set.

When all dependency blockers are resolved the task returns to Ready
automatically. Question blockers work the same way after the question is
answered or deleted. **Blocked by** shows only unresolved blockers. Resolved
blockers are summarized separately under **Earlier blockers**; completed
dependencies remain available under **Depends on**.

### Task results

The task detail modal has a **Result** tab. Each successful worker attempt
creates a result version containing the final assistant report.

The coordinator normally approves or rejects results automatically. If a
failed run needs to be resumed, Team shows **Retry review**. It adopts
orphaned Review tasks and reruns the review without reopening completed
work.

The same actions remain available manually:

- **Approve** marks the latest result `approved` and moves the task to Done.
- **Reject** marks it `rejected` and returns the task to Ready.
- A later attempt creates a new version; previous versions stay visible.
- Execution logs remain available in the **Execution logs** tab.

### Plan approval

For an inactive conversation, choose **Open team session** on the board to
review the plan. For the active team session, the board shows a banner:

```text
Team plan awaiting approval
```

Click **Approve & start** to move planned backlog tasks to Ready and start the
queue. If the coordinator is still finishing its response, the button is disabled
and shows **Coordinator is finishing…**.

### Queue

- **Start queue** starts worker scheduling.
- **Pause queue** cancels active workers and returns them to Ready.
- When the active team run is paused, **Start queue** behaves as **Resume run**.

## Questions

Questions are displayed as board-like columns:

| Column | Meaning |
|---|---|
| **Needs your answer** | Waiting for a human answer |
| **Coordinator deciding** | The coordinator is handling the decision |
| **Answered by me** | Answered by the user |
| **Answered by AI** | Answered by a non-human actor |

Answering is available only for unanswered questions. Resolved questions show
the selected/custom answers and the answer time. A blocked task links directly
to its question, and a question links back to its board task.

Question sets can be deleted from their card.

## Usage

Usage can be grouped by:

- model;
- session;
- run → task → attempt.

Model and session views show input/output tokens, cache/reasoning and request
counts. **By run** expands each run into tasks and attempts, with calendar time,
worker sum, union of active intervals, waiting, pause, unclassified time,
retries, actual model/effort and cached tokens. Missing timings appear as `—`.

`GET /api/usage/export?id=<workspace>` and `conclave metrics export [--db path]
[--out file]` export anonymized metrics without a live model server. IDs are
hashed; prompts, tool arguments, file contents, keys and absolute paths are not
included.

## Agents

The Agents view is a live list of running model agents. Each row shows:

- agent kind and ID;
- related board task;
- worker/profile role;
- provider and model;
- context usage;
- input/output tokens;
- running time and request count;
- current phase/tool.

Actions:

- **Open task** switches to Board and opens the task detail modal.
- **Profile** switches to Config → Profiles.
- When no agent is running, **Last attempt** links to the latest task attempt
  and to Usage by run.

The list is refreshed every two seconds while the view is open. Agents
disappear when their run finishes or is cancelled.

### Profile chain and scope

Profiles shows the next-run chain **Chat → Coordinator → Workers → Retry** with
the source of each value, configured worker slots versus `max_parallel`, and a
warning when external providers receive code/context. **For this project**
writes a workspace override; **Default for new projects** writes the global
profile. Unsaved changes list the affected roles, and models recorded in history
are shown separately from the next-run setting.

## Global config

The Config view manages the global configuration and is accessible without
opening a workspace:

- providers and base URLs;
- API keys;
- models and capabilities;
- remote model discovery;
- profiles;
- worker routing, complexity ranges and concurrency limits;
- MCP servers (stdio/HTTP, command/url/headers/environment, enabled);
- native web search provider and keys;
- global default profile;
- web server listen address;
- worker instances and complexity ranges;
- per-profile LLM timeouts.

See [configuration.md](configuration.md) for the YAML schema.

## Notifications

The server exposes:

- `/ws?id=<workspace-id>` for workspace events;
- `/ws/global` for events from all workspaces.

Toasts show events from other workspaces with the source workspace name.
The workspace list refreshes when global events arrive.

## Reload and reconnect behavior

The frontend treats the server as authoritative:

- workspace summary is loaded from `/api/state` without transcript history;
- chat history is loaded in pages from `/api/transcript` with a stable global
  cursor (older pages keep message indexes for revert/fork/regenerate);
- Board lists are compact summaries; specs, diffs, comments and logs load from
  the task detail/log endpoints on demand;
- reconnects, visibility returns and event sequence gaps resync the affected
  resources; background failures set a visible stale-data banner;
- related events are coalesced per resource with one request in flight and one
  deferred request, and reads are cancelled on workspace switch;
- streamed deltas update the visible chat for responsiveness.

This means a browser reload during an agent run should restore the session,
mode, messages, team plan and running status.

## Developer workflow

Backend:

```bash
go test ./...
go build -o conclave ./cmd/conclave
```

Frontend:

```bash
cd web
npm install
npm run dev
```

The Vite dev server proxies `/api` and `/ws` to `127.0.0.1:8787` by default.
Use a different backend port with:

```bash
CONCLAVE_WEB_TARGET=http://127.0.0.1:8811 npm run dev
```

Production build:

```bash
cd web
npm run build
cd ..
go build -o conclave ./cmd/conclave
```

Vite writes assets to `internal/web/dist/`, which is embedded into the Go
binary.
