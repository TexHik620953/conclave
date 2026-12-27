# Configuration

Conclave reads YAML configuration from two locations and merges them:

1. global: `~/.config/conclave/config.yaml` on Linux/macOS, `%AppData%\conclave\config.yaml` on Windows
2. project: `<workspace>/.conclave/config.yaml`

Omitted project values inherit the global configuration. Explicit project
values override it within the permission limits below. Provider connections,
API keys, models and default profiles live only in the global config; a new
workspace starts with a minimal `version: 1` project file. Project configs
may tighten permissions, override prompts/verification/search endpoint and
define workspace profile overrides. Changing the search provider or endpoint
in a project drops the inherited search key.

Use `conclave config path` to print the project path and
`conclave config validate` to validate the merged result.

Fresh installations seed the global config with a free-only OpenRouter profile
(`deepseek/deepseek-chat-v3-0324:free` and `qwen/qwen3-coder:free`). Local
Ollama (`qwen3.5:9b`) is always present in `providers` but is not selected as
the default profile. Existing explicit provider/profile settings are not
replaced when opening a workspace. Models and worker retry models must advertise
`capabilities.tools: true`; otherwise Reconcile reports the worker unavailable
before a task is claimed. Runtime compacts history before every model request at
75%/50% of available input, repairs incomplete tool groups, and blocks unchanged
verification retries. Writing workers with shell access get `go_check` for
gofmt/diagnostics/compact diff; read-only roles can use `read_symbol`.
Completed branches can be reviewed early while unrelated workers continue;
decisions are merged sequentially and dependent task bases are refreshed before
they are dispatched. The queue wakes on Board events with a slow fallback poll.

Timing and token metrics are available as anonymized JSON with
`conclave metrics export [--db path] [--out file]` (or Web
`/api/usage/export`). The export needs only SQLite, not a running model.

## Minimal example

```yaml
version: 1
default_profile: default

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

profiles:
  default:
    agent:
      model: openrouter/deepseek/deepseek-chat-v3-0324:free
      effort: medium
      temperature: 0.2
      max_steps: 120
    master:
      model: openrouter/deepseek/deepseek-chat-v3-0324:free
      effort: high
      max_steps: 80
    workers:
      - id: coder
        model: openrouter/deepseek/deepseek-chat-v3-0324:free
        effort: medium
        complexity: [1, 2, 3]
        instances: 4
        max_steps: 120
        tools:
          - read_file
          - write_file
          - edit_file
          - list_dir
          - glob
          - grep
          - shell
          - git
    limits:
      max_parallel: 8
      max_iterations: 6
```

## Workspace profile

Each workspace may select an active profile:

```yaml
# <workspace>/.conclave/config.yaml
workspace_profile: cheap
```

In **Settings → Profiles**, selecting a row opens it for editing. **Use in
this project** activates it and resets the current session’s model and effort
to the Chat defaults. Saving profile edits keeps the session’s current model
if it is available. The **Active** badge identifies the project's selection.

- **For this project** saves a local copy. **Remove override** returns to the
  shared definition if one exists.
- **Global profile** opens the shared version even when the project has its
  own copy. Changes apply to projects that inherit this definition.
- **Global default profile** immediately changes the fallback for projects
  without an explicit selection. CLI `-p` takes precedence in headless and TUI runs.

## Providers

Open **Settings → Models → Add provider**. Use **OpenAI-compatible** for
a base URL and optional key, or **ChatGPT plan** to sign in through the browser.
Use **Test connection & find models** to discover models, or **Add manually**.
Expand a model to edit token limits and capabilities. Select an assigned role
to jump to that field in Profiles. Deletion checks global profiles and the
overrides of open workspaces, including retry models. Review closed projects
separately before removing a connection.

Changing the URL requires a replacement key or prior removal of the saved
key. Connections using ChatGPT or custom headers require a separate provider
for a different address.

| Field | Description |
|---|---|
| `base_url` | OpenAI-compatible base URL, without `/chat/completions` |
| `api_key` | API key; `${ENV_VAR}` expansion is supported |
| `max_parallel` | Provider-wide worker concurrency limit |
| `headers` | Optional extra HTTP headers |
| `models` | Models enabled for this provider |

Model IDs may contain slashes, for example `deepseek/deepseek-chat-v3-0324:free`
under the OpenRouter provider. The first slash in a model reference separates
provider and model:

```yaml
model: openrouter/deepseek/deepseek-chat-v3-0324:free
```

### Models

| Field | Description |
|---|---|
| `context` | Context window in tokens |
| `max_output` | Maximum output tokens |
| `capabilities.tools` | Model supports tool calls |
| `capabilities.reasoning` | Model exposes reasoning content |
| `capabilities.effort` | Model supports reasoning effort |
| `effort_map` | Optional mapping from Conclave effort names to provider values |

Profiles show **Not used** when the model does not accept reasoning effort.
The saved choice survives a model switch. An arrow shows the value sent to
the provider: `ultra` becomes `high` unless `effort_map` maps it differently.

Chat Completions and Responses use `max_output` as the per-request ceiling.
A smaller request budget or the remaining context after the estimated input
and a 512-token margin can reduce it. For example, a 272,000-token model with
`max_output: 131072` can request all 131,072 tokens for a short prompt.
If the limit is missing or covers the entire context window, Conclave falls
back to `8192` unless a smaller usable request budget was supplied.

## Profiles

In **Settings → Profiles → New profile**, choose a workflow or copy the selected
profile. Templates reuse the selected profile’s Chat, coordinator and matching
worker models, retry settings and limits. New roles use a related role’s model
when possible, then fall back to Chat. Each workflow defines its own tools,
complexities and instructions. Creating a profile leaves the active selection
and global default unchanged.

| Workflow | Team assignments |
|---|---|
| Analysis | Researcher gathers evidence; analyst summarizes requirements and risks. |
| Development | Coder implements changes, senior handles C4–5, researcher investigates dependencies. |
| Testing | Researcher identifies risks; tester and verifier run available checks without file editing tools. |
| Full cycle | Analysis and research, implementation, testing and final verification. |
| Code review | Researcher and reviewer inspect changes and report findings without file editing tools. |

`team_instructions` guides planning. Each worker’s `responsibility` is shown to
the coordinator and included in that worker’s instructions. Changing the role
keeps its configured tools. **Effective access** reflects the current permission
policy. Chat’s **Plan / Act** switch is independent of Team worker access.

### Agent

Build-mode agent.

```yaml
agent:
  model: openrouter/deepseek/deepseek-chat-v3-0324:free
  effort: medium
  temperature: 0.2
  max_steps: 120
```

### Master

Conclave planning and review agent.

```yaml
master:
  model: openrouter/qwen/qwen3-coder:free
  effort: high
  max_steps: 80
```

### Workers

Workers execute board tasks.

| Field | Description |
|---|---|
| `id` | Worker role, for example `coder`, `senior`, `researcher` |
| `responsibility` | Focus for the worker within its assigned task |
| `model` | Model reference |
| `effort` | `low`, `medium`, `high` or `ultra` |
| `retry_model`, `retry_effort` | Optional changes after a failed attempt. Each omitted value keeps its first-attempt setting. |
| `complexity` | Complexity levels this worker may claim |
| `instances` | Maximum simultaneous tasks for this worker |
| `tools` | Optional tool subset |
| `prompt` | Optional prompt override key |
| `max_steps` | Maximum agent steps per task |

Worker concurrency is limited by:

```text
min(
  worker.instances,
  provider.max_parallel,
  profile.limits.max_parallel
)
```

Provider concurrency is configured only at the provider level. Profiles no
longer duplicate it.

### Timeouts

Per-profile model response timeouts:

```yaml
timeouts:
  first_token: 300s
  idle: 300s
```

- `first_token` — how long to wait for the first streamed token.
- `idle` — maximum silence between stream chunks after the response starts.

Environment variables `CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT` and
`CONCLAVE_LLM_IDLE_TIMEOUT` remain fallbacks when a profile does not set values.
Timeout failures retry once, then fail the request/task.

### Limits

```yaml
limits:
  max_parallel: 8
  max_iterations: 6
```

`max_iterations` controls how many Conclave task pools a run may execute.

### Runtime policy switches

Optional per-profile flags let new runs opt out of individual runtime policies
without resetting old runs. Omitted flags default to `true`:

```yaml
runtime:
  early_review: false     # disable early review of completed branches
  context_budget: false   # keep full history; H2 compaction is skipped
```

Each new Team run snapshots `policy_version`, `policy_reason`, `early_review`
and `context_budget` fields so its behavior remains explainable after a restart
or profile change. If at least 2 of the newest 3 terminal runs in the session
failed, optional experiments (`early_review`, `context_budget`) are automatically
disabled for new runs with a recorded reason; a healthy streak re-enables them.
Changing a profile affects only new runs/tasks; queued or resumed work keeps its
saved run policy where applicable.

## Permissions

```yaml
permissions:
  shell: allow
  write: allow
  outside_cwd: deny
  network: allow
  yolo: false
```

Global `deny` for shell, write or network takes precedence over project
settings. Enable `outside_cwd: allow`, `allow_private_network: true` or
`yolo: true` in the global file first. A project may disable these opt-ins.
These settings govern individual tools; they do not sandbox project code.
In **Profiles → Effective permissions**, each permission shows its source
(`default`, `global` or `workspace`). Blocked workspace requests appear next
to the effective limit. The panel describes saved policy across profiles.

`allow` and `deny` are enforced. `ask` is reserved for a future interactive
approval flow and currently behaves like the default value. `outside_cwd: deny`
is strongly recommended for untrusted workspaces.

## MCP servers

Conclave can connect to MCP servers:

```yaml
mcp:
  local:
    type: stdio
    command: ["node", "/path/to/server.js"]
    environment:
      TOKEN: ${MCP_TOKEN}
    enabled: true

  remote:
    type: http
    url: https://example.com/mcp
    headers:
      Authorization: Bearer ${MCP_TOKEN}
```

Connected MCP tools are available to Chat in Act mode and to Team and Board
workers with write access. Read-only workers cannot call MCP tools.

### Example presets

```yaml
mcp:
  playwright:
    type: stdio
    command: ["npx", "-y", "@playwright/mcp@latest"]

  github:
    type: stdio
    command: ["npx", "-y", "@modelcontextprotocol/server-github"]
    environment:
      GITHUB_PERSONAL_ACCESS_TOKEN: ${GITHUB_TOKEN}

  sqlite:
    type: stdio
    command: ["uvx", "mcp-server-sqlite", "--db-path", "/path/to/db.sqlite"]

  remote:
    type: http
    url: https://example.com/mcp
    headers:
      Authorization: Bearer ${MCP_TOKEN}
```

Install the corresponding Node/Python package first. The Web UI shows the tool
names exposed by each server (`mcp__<server>__<tool>`).

## Prompt overrides

Prompt text can be overridden by key:

```yaml
prompts:
  worker: |
    You are a careful implementation worker...
  worker.coder: |
    You are the coder worker...
  reviewer: |
    Review the proposed changes...
```

Supported keys include `worker`, `worker.<worker-id>` and mode-specific prompt
keys used by `internal/prompt`.

## Web server address

The address used by `conclave serve` is stored in the global config:

```yaml
server:
  address: 127.0.0.1:8787
```

Examples:

```yaml
server:
  address: 0.0.0.0:8811   # all interfaces
  address: ":8811"        # all interfaces
```

`conclave serve --addr HOST:PORT` overrides the config value.

The Web UI has **Settings → Server** for this setting. Changes require a
server restart. Binding to `0.0.0.0` exposes the unauthenticated web UI to the
network; use a firewall or reverse proxy.

### Server logs

`conclave serve` keeps `server.jsonl` and one rotated `server.jsonl.1` beside
the global configuration, up to 1 MiB each. If writing fails, the server
continues with an in-memory history. Each entry contains an event type,
time, severity and, when available, duration and workspace/session/run/task
IDs. API failures record the route and HTTP status. Message bodies, tool
output, full local paths, provider error bodies and credentials are excluded.

Open **Server logs** below **Settings** or **Logs** on a failed chat request.
The dialog starts with the latest 50 matching events for this workspace and
the server. **Issues only** includes warnings and errors. Search covers the
most recent 500 events across the server, including IDs. Refresh to see new
events; expand a row for IDs and the UTC timestamp. **Copy shown** copies
only the loaded matches as JSON Lines. Detailed task output stays on the
task's **Execution logs** tab.

## Web search

Native `web_search` supports four providers:

```yaml
search:
  provider: tavily          # tavily | brave | searxng | exa
  api_key: ${TAVILY_API_KEY}
  base_url: ""              # required for searxng
  max_results: 5
```

Provider keys:

| Provider | Key | Base URL |
|---|---|---|
| `tavily` | `TAVILY_API_KEY` | fixed |
| `brave` | `BRAVE_API_KEY` | fixed |
| `exa` | `EXA_API_KEY` | fixed |
| `searxng` | none | required |

The tool accepts `query`, `max_results`, `recency`, `include_domains` and
`exclude_domains`. Configure it in **Settings → Web search**.

## Web fetch

`web_fetch` supports HTML → Markdown conversion, JSON pretty-printing and plain
text. Private/loopback network access is blocked by default.

Allow private addresses only for trusted local setups:

```yaml
permissions:
  allow_private_network: true
```

## MCP management

In **Settings → MCP servers**, choose **Local process** for a command and
environment variables, or **HTTP endpoint** for a URL and headers. Quote
arguments containing spaces, for example `"C:\Local Tools\run.exe" --stdio`.
Switching transports removes the previous transport’s fields on save. Environment
variables in `command`, `environment`, `headers` and `url` are expanded from the
process environment.

## Environment variables

| Variable | Purpose |
|---|---|
| `OPENROUTER_API_KEY` | API key for the free OpenRouter models in the seeded profile |
| `CONCLAVE_DB` | Override the global SQLite path used by CLI helpers |
| `CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT` | Time to first token, default `180s` |
| `CONCLAVE_LLM_IDLE_TIMEOUT` | Max stream idle time, default `180s` |
| `TAVILY_API_KEY` | Tavily web search key |
| `BRAVE_API_KEY` | Brave Search key |
| `EXA_API_KEY` | Exa search key |
| `XDG_CONFIG_HOME` | Override the global config directory |

Workspace databases are normally stored under:

```text
<workspace>/.conclave/conclave.db
```

The standalone `conclave sessions` command uses `CONCLAVE_DB` or the default
global data directory.

Project IDs are local opaque identifiers assigned on creation. The workspace
database also records path and origin history. Adding, changing or removing
`origin` at a known path keeps the same project. A copied workspace on another
path without a matching origin asks for explicit confirmation (Web dialog or
`/link` in TUI) before its existing tasks are linked; nothing is linked or
overwritten automatically. Worktrees, checkpoints and run paths outside the
currently opened workspace are never resumed.

## Timeouts and long-running models

A provider may take longer than expected to emit the first token, especially
with a large context or reasoning models. Increase limits without rebuilding:

```bash
export CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT=300s
export CONCLAVE_LLM_IDLE_TIMEOUT=300s
./conclave serve --addr 127.0.0.1:8787
```

Prefer per-profile values in `profiles.<name>.timeouts`; environment values are
used only when the profile leaves them empty.

Timeout failures are retried once before the task is reported as failed. The
worker checkpoint remains available for retry.

## Updating configuration at runtime

The web UI **Settings** view can:

- add, edit and delete providers;
- save/clear API keys;
- fetch remote model lists;
- add/edit/delete models;
- edit profiles and worker settings.

Provider credentials and model definitions are global. Profile changes use
the selected scope. Idle workspaces reload the configuration.

If a workspace has an active agent, Conclave run or queue, the config is saved
but cannot be applied to that live runtime. The API returns a warning and the UI
shows it as a toast. Restart the server or wait until the workspace is idle and
reload configuration to apply it.

## Team worker access

The approval preview shows the access derived from each worker's `tools`
and effective permissions. The worker ID is a label, not a permission.

- `inspect`: structured reads, no shell or file edits.
- `verify`: inspection plus `run_check` when checks are available. A tool list
  with `shell`/`run_check` and no file editing tools selects this role.
- `write`: `write_file` or `edit_file`, subject to `write_scope`. An empty
  tool list selects the default write-capable tool set. Shell access depends
  on the tool list and permissions. `write: deny` removes write access.

QA checks are selected by number from the verification commands below.
`create_fixture` accepts text (16 inputs per attempt, up to 64 KiB each).
`run_check(check_id, fixture_id)` receives the selected input on stdin and
as a temporary file named by `CONCLAVE_FIXTURE`. IDs expire with the attempt.
Each invocation exports the Git index to a fresh directory, rejects symlinks,
uses a limited environment and removes the directory on exit. Untracked
dependencies, Git metadata and unstaged edits are unavailable there.

Only approve trusted repositories and commands. Project code runs with your
OS permissions and can access other paths. For untrusted code, disable shell
and external executors or use an isolated environment. `shell: deny` also
blocks automatic checks and records a verification failure when checks exist.

## Deterministic verification

Conclave runs deterministic checks before accepting a worker result and on the
integration branch before a Team run completes. Go repositories default to
`go test ./...` when `verification.commands` is omitted:

```yaml
verification:
  commands:
    - go test ./...
    - go vet ./...
```

Set the config in the global or project `.conclave/config.yaml`. A failing
command keeps the worker checkpoint, records bounded output on the task, and
feeds the failure back to the next attempt. Integration failures stop
`finish_run` instead of reporting a false completion.
The runner captures up to 64,000 bytes per command, keeping the beginning
and end. In Git worktrees, a change to HEAD, tracked content or non-ignored
artifacts during automatic verification fails the check. Keep generated
files in temporary directories or clean them up before checks finish.

`verify.Commands` also detects multiple Go modules below the workspace and runs
`go -C <module> test ./...` for each. With no configured or detected recipe the
status is `unverified`, not `passed`. Task `verification` entries are evidence,
not commands: an exact configured command or `check:<1-based index>` requests a
trusted check; other text is recorded as manual evidence. A missing explicit
check reference fails the task, and research tasks record `not_applicable`.

Applying a completed Team run uses `Preview & apply` in Web or `/apply` in TUI.
The preview shows target branch/SHA, integration SHA, files, diff, conflicts,
verification evidence and application state. If the target base moved, the
preview asks to reverify the merged result; if checks are not `passed`, apply
requires an explicit confirmation checkbox (or `/apply confirm unverified`).
Dirty worktrees, wrong branches and merge conflicts block apply without touching
user files. A repeated apply is safe; an external merge is detected from Git.

## Retry escalation

Workers can switch model and effort after the first failed attempt:

```yaml
workers:
  - id: coder
    model: ollama/qwen3.5:9b
    effort: medium
    retry_model: openrouter/qwen/qwen3-coder:free
    retry_effort: high
```

Attempts resume from the task checkpoint, including transcript history and
deterministic verification feedback. Review rejections also keep the checkpoint
until the task is approved.
