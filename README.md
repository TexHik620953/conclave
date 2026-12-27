# Conclave

**Conclave is a local-first coding assistant for Git repositories.**

It combines a terminal UI, a browser UI, a persistent project board, isolated
Git worktrees and an OpenAI-compatible model gateway. Work with one agent in
**Chat** or review a coordinator's plan in **Team** before starting workers.

Conclave is a single Go binary with an embedded Vue web UI. All workspace state
is stored locally under `.conclave/`.

  License: [MIT](LICENSE)
  Go: 1.26+
  Web UI: Vue 3 + Vite
  Storage: SQLite
  Providers: any OpenAI compatible API (OpenAI, OpenRouter, DeepSeek, local
  gateways, etc.)



## Features

### Two working modes

  **Chat** (internal `build`) — one coding agent with file, shell, git and web
  tools. Use **Act** or **Plan** for normal or read only turns.
  **Team** (internal `conclave`) — a coordinator plans a dependency DAG, you
  approve the plan, and workers execute tasks in parallel isolated git
  worktrees.

[TUI commands, legacy names and boundaries](docs/terminology.md) explains the
mapping between visible labels, `/mode`, `/queue`, `/apply`, `/resume` and
Chat/Team actions.

### Persistent project board

  Jira like task board stored in SQLite.
  Dependencies, priorities, complexity classes, write scopes and acceptance
  criteria.
  Tasks waiting on unfinished dependencies are **Blocked** with clickable
  blocker links to the blocking task or question.
  Atomic task claims with leases and heartbeats.
  Worker selection by complexity range and provider concurrency limits.
  Task attempts, execution logs, comments, branches and commits.
  Review workflow: `Backlog → Ready → In Progress → Review → Done`.
  Result versions for review: every worker attempt records its final result.
  The Team coordinator calls `review_results` for tasks in its run. Review
  can start while independent workers continue. **Retry review** resumes
  the current run's review. Use `conclave board adopt <run_id>` explicitly
  to attach unowned Review tasks.
  Workers cannot create tasks. They use `suggest_task`, and the master decides
  whether to create follow up work.
  Failed/paused work keeps a checkpoint and can continue from the same worktree.
  Workers may request decomposition: child tasks inherit parent constraints,
  acceptance references and a structured handoff, and start from a parent
  snapshot when the parent already changed files.
  Automatic worker retries (3 by default).
  After retries are exhausted the task returns to **Backlog** with a small **FAILED** badge and preserved checkpoint.
  Moving that task back to Ready resumes from the checkpoint.

### Workspaces and sessions

  Open multiple workspaces at the same time.
  One shared active session per workspace; switching is a workspace operation.
  Session history survives reloads and server restarts.
  Workspace registry with active agents, open tasks and pending questions.
  **Remove from list** (historically **Forget**) removes a workspace from the
  registry without deleting its files, conversations, tasks or `.conclave/`
  data.

### Web UI

  Chat and Team conversations with separate drafts, shared history and
  **Send to Team** for turning a message into an editable team goal.
  Board, Questions, Usage, Agents and Settings views.
  Streaming responses, thinking blocks, tool cards and syntax highlighting.
  Global notifications across workspaces.
  Reconnect and state resynchronization after a reload.
  Per model/session/task token usage.
  Runtime provider/model configuration.
  Native web search (Tavily, Brave, SearXNG, Exa) and Markdown web fetching.
  MCP server management and tool discovery.

### Questions workflow

  Agents can ask single choice, multiple choice or custom text questions.
  Questions are grouped into board like columns:
  **Needs your answer / Coordinator deciding / Answered by me / Answered by AI**.
  Answering an autonomous question unblocks the related task.

### Multi repository workspaces

A workspace may be:

  a single git repository;
  a group directory containing several independent git repositories.

For group workspaces, Conclave selects the repository per task using write
scope, component and task text. Worktrees live under
`.conclave/board/<repository>/`.

### Reliability

  Provider HTTP retries for transient failures.
  Configurable first token and stream idle timeouts.
  Dangling tool calls are repaired after a crash.
  Paused/failed tasks resume in the same worktree with their message history.
  Conclave plan approval is persisted and restored after restart.
  Graceful web server shutdown on `SIGINT`/`SIGTERM`.



## Requirements

  Go **1.26+**
  Git
  Node.js **22+** and npm only if you build the web UI from source

Supported platforms: Linux, macOS and Windows. Git is required. On Windows the
shell tool uses `sh.exe` from Git for Windows, the same approach GitHub CLI uses
for shell aliases.



## Quick start

### 1. Build

```bash
git clone https://github.com/texhik/conclave.git
cd conclave
make build
```

Or build directly:

```bash
go build -o conclave ./cmd/conclave
```

The repository includes the embedded web assets, so `go build` works without
running npm.

### 2. Create a workspace configuration

```bash
./conclave config init
```

This creates a minimal `.conclave/config.yaml`. Providers, API keys, models
and the default profile live in the global configuration (seeded on first
use):

```text
Linux/macOS: ~/.config/conclave/config.yaml
Windows:     %AppData%\conclave\config.yaml
```

Project specific permissions, prompt overrides and workspace profile
overrides may be kept in `.conclave/config.yaml`.

### 3. Provide API keys

```bash
export OPENROUTER_API_KEY="your-key"
```

Keys can also be entered in **Settings → Models**. The initial profile uses
free OpenRouter models. Local Ollama is available for explicit selection.

### 4. Run

Terminal UI:

```bash
./conclave
```

Browser UI:

```bash
./conclave serve --addr 127.0.0.1:8787
```

The address can also be stored globally:

```yaml
server:
  address: 127.0.0.1:8811
```

and configured in **Settings → Server**. CLI `--addr` overrides it.

Then open <http://127.0.0.1:8787>.

Headless one shot prompt:

```bash
./conclave run "find and fix the failing test"
./conclave run -p default "explain this repository"
```



## Configuration

Conclave merges two YAML files:

1. global: `~/.config/conclave/config.yaml` (Windows: `%AppData%\conclave\config.yaml`)
2. project: `<workspace>/.conclave/config.yaml`

Project profiles can override global profiles. Providers and keys are global.
API keys support environment expansion:

```yaml
providers:
  openrouter:
    base_url: https://openrouter.ai/api/v1
    api_key: ${OPENROUTER_API_KEY}
    max_parallel: 8
    models:
      deepseek/deepseek-chat-v3-0324:free:
        context: 128000
        max_output: 8192
        capabilities:
          tools: true
          reasoning: false
          effort: false
      qwen/qwen3-coder:free:
        context: 128000
        max_output: 8192
        capabilities: {tools: true}
```

Profiles define the agent, master and worker pool:

```yaml
profiles:
  default:
    agent:
      model: openrouter/deepseek/deepseek-chat-v3-0324:free
      effort: medium
    master:
      model: openrouter/qwen/qwen3-coder:free
      effort: high
    workers:
      - id: coder
        model: openrouter/deepseek/deepseek-chat-v3-0324:free
        effort: medium
        complexity: [1, 2, 3]
        instances: 4
    limits:
      max_parallel: 8
      max_iterations: 6
    timeouts:
      first_token: 180s
      idle: 180s
```

Choose the active workspace profile in **Settings → Profiles**. The choice is
stored as `workspace_profile` in `<workspace>/.conclave/config.yaml` and is used
by Chat, Team and Board tasks in that workspace.

Worker concurrency is the minimum of:

```text
worker.instances,
provider.max_parallel,
profile.limits.max_parallel
```

See [docs/configuration.md](docs/configuration.md) for the full schema,
permissions, MCP servers, prompt overrides and timeouts.



## Web UI

```bash
./conclave serve --addr 127.0.0.1:8787
```

Open the URL printed by the server.

Main views:

| View | Purpose |
|---|---|
| **Chat** | Act or Plan, streaming responses, tool activity and conversation history |
| **Team** | Review plans, start or pause workers, preview and apply a completed run |
| **Board** | Tasks, queue, attempts, logs, comments and result review |
| **Questions** | Questions grouped by state and author |
| **Usage** | Token shares by period, model and session; timings and retries by run, task and attempt |
| **Agents** | Live agents, tasks, models, context and token usage |

Open **Settings** from Workspaces for global configuration or from the sidebar
to select a profile and edit project overrides. The sidebar also shows current
task, agent and question counts.

For frontend development:

```bash
# Terminal 1
./conclave serve --addr 127.0.0.1:8787
# Terminal 2
cd web
npm ci
npm run dev
```

See [Web UI](docs/web-ui.md) and the [interface audit (RU)](docs/ui-ux-audit.md).



## Team workflow

1. Open a **Team** session (TUI legacy name: Conclave).
2. Describe the goal to the coordinator.
3. The coordinator inspects the repository and calls `submit_plan`.
4. Planned tasks appear in **Backlog** as a preview.
5. Review the plan and click **Approve & start** (TUI: `/approve`).
6. Tasks move to **Ready**, workers claim them and run in isolated worktrees.
7. Successful tasks move to **Review** with a branch and commit.
8. The coordinator reviews ready branches (including early independent
   branches) and either asks for another pool or finishes.
9. Apply/merge work only when you explicitly choose **Preview & apply** (TUI:
   `/apply`).

While the master is still finishing its response, approval is disabled. This
prevents workers from starting while the planning turn is still active.



## Board and queue

The board belongs to the workspace and is shared by all sessions.

Typical statuses:

```text
backlog → ready → claimed → in_progress → review → done
                   ↘ blocked
                   ↘ backlog + FAILED badge (retries exhausted)
                   ↘ cancelled
```

  Only **Ready** tasks are visible to the queue.
  The queue is off until you start it.
  Pausing interrupts active workers and returns them to **Ready**.
  Resuming reuses their worktree, branch and conversation checkpoint.
  Ordinary errors exhaust retries into **Backlog**. Budget, scope, provider
  and repeated verification failures can put a task in **Blocked** sooner.
  Check its attempt log before resuming.

## Pause, crash recovery and continuation

When a worker is interrupted:

  its worktree and branch are preserved;
  the assistant/tool message history is checkpointed;
  incomplete tool calls are repaired before continuation;
  the next attempt resumes in the same worktree instead of starting from zero.

An existing task worktree is reattached when its checkpoint file is missing
after an abrupt stop.

Conclave run state, pending plans and messages are also restored when the web
server restarts.



## Multi repository workspaces

For a group workspace:

```text
my platform/
  service api/       # git repository
  service worker/    # git repository
  infrastructure/    # git repository
```

Conclave detects immediate child repositories. For each task it chooses one
repository by matching:

1. `write_scope`
2. `component`
3. task title
4. task description

Repository short names also work: `node go` matches `liberator node go`.

If no hint matches and several repositories exist, the first repository is used
as a deterministic fallback. Prefer explicit `write_scope` or `component` values
for multi repository tasks.



## CLI reference

```text
conclave                       start the TUI
conclave tui [-p profile]      start the TUI with a profile
conclave serve [--addr HOST:PORT]  start the web UI
conclave run [-p profile] ...  run one prompt headlessly
conclave config init           create .conclave/config.yaml
conclave config validate       validate merged configuration
conclave config show           print a configuration summary
conclave config path           print the project config path
conclave models                list configured models
conclave sessions              list recent sessions
conclave metrics export        export anonymized local metrics offline
conclave backup --out file     verified consistent SQLite snapshot (WAL safe)
conclave cleanup [--apply]     list or remove merged clean Board worktrees
conclave bench collect --db file --variant A|B  collect run observations
conclave bench report --input file  summarize A/B observations as Markdown
conclave version               print version
conclave help                  show help
```

### Environment variables

| Variable | Purpose |
|---|---|
| `OPENROUTER_API_KEY` | API key for the free OpenRouter models in the seeded profile |
| `CONCLAVE_DB` | Override the SQLite database path |
| `CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT` | Fallback first token timeout |
| `CONCLAVE_LLM_IDLE_TIMEOUT` | Fallback stream idle timeout |
| `CONCLAVE_QWEN_REASONING_FALLBACK` | Retry a Qwen 3.5 turn that only produced reasoning once without thinking; set `0` to disable |
| `XDG_CONFIG_HOME` | Override the global config location |
| `CONCLAVE_SHELL` | Override the shell used by `shell` and background jobs |



## Repository layout

```text
cmd/conclave/       CLI entry point
internal/agent/     model tool loop
internal/app/       application composition root and sessions
internal/board/     task queue, worktrees, checkpoints
internal/conclave/  master coordinator and run state
internal/config/    YAML configuration
internal/domain/    shared domain types
internal/gitx/      git CLI adapter
internal/llm/       OpenAI compatible client and retry logic
internal/mcp/       MCP client integration
internal/proc/      process groups, shell lookup, tree kill
internal/prompt/    system/master/worker/reviewer prompts
internal/questions/ agent questions and answer workflow
internal/store/     SQLite persistence
internal/tools/     built in tools and permissions
internal/tracker/   board/task persistence
internal/tui/       Bubble Tea UI
internal/usage/     token usage aggregation
internal/web/       HTTP/WebSocket API and embedded web bundle
web/                Vue 3 frontend sources
docs/               architecture, configuration and troubleshooting
```



## Development

```bash
make test          # go test ./...
make race          # go test -race ./...
make vet           # go vet ./...
make fmt           # gofmt
make web           # install and build the Vue UI
make build         # build the Go binary
make check         # tests, vet and web build
```

After changing frontend sources:

```bash
cd web
npm ci
npm test
npm run test:browser  # builds the embedded assets and runs Chrome
cd ..
go test ./...
go build -o conclave ./cmd/conclave
```

The Vite output is written to `internal/web/dist/` and embedded into the Go
binary. Use `npm run build` in `web/` for the build alone. The Chrome suite
uses isolated projects and local test providers; set `CHROME_BIN` if needed.

More:

  [Architecture](docs/architecture.md)
  [Configuration](docs/configuration.md)
  [Web UI](docs/web-ui.md)
  [Troubleshooting](docs/troubleshooting.md)



## Security notes

  The web server binds to `127.0.0.1` by default. It has no authentication layer;
  do not expose it to untrusted networks without a reverse proxy and access
  controls.
  API keys are stored in the global config or supplied through environment
  variables. Do not commit `.conclave/` or the global config file.
  Permissions control access to worker tools. Commands and project checks
  run with your system access. Review `permissions` and only run trusted code.
  `.conclave/` contains the database, logs and worktrees. Back it up if the
  workspace state matters.



## License

MIT. See [LICENSE](LICENSE).
