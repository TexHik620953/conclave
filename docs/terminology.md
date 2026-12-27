# Terminology and command boundaries

The Web UI uses **Chat** and **Team**. The TUI and stored sessions keep the
mode names `build` and `conclave`. Each session has a single mode.

| Web label | TUI command or API | Meaning |
|---|---|---|
| **Chat · Act** | `/mode build`, `plan_only=false` | One agent can use file, shell, Git and web tools subject to permissions. |
| **Chat · Plan** | `/plan`, `plan_only=true` | Read-only Chat turn. |
| **Retry / Regenerate / Continue** | `/api/chat/regenerate`, `/api/chat/continue` | Retry a saved turn or continue a partial response. Commands target the active conversation. |
| **Team** | `/mode conclave` | A coordinator (`master`) plans dependent tasks. The conversation shows coordinator messages. Each worker attempt has its own log on Board. |
| **Approve & start** | `/approve` | `submit_plan` creates a preview in Backlog. Approval releases tasks to the Board queue. |
| **Pause run / Resume run** | `/pause`, `/resume` | Stop scheduling and interrupt active work, or continue the run from its worktrees, checkpoints and plan. |
| **Retry review** | `/resume` after a failed review | Restart coordinator review. Tasks in Review still require a decision. |
| **Start queue / Pause queue** | `/queue start`, `/queue pause`, `/queue status` | Schedule Ready tasks within the worker and provider limits. Team uses the same project queue. |
| **Preview & apply** | `/apply`, `/apply reverify`, `/apply confirm [unverified]` | A completed run can be merged into the target branch after reviewing its commits. Unverified results require separate confirmation for that preview. |
| **Board** | `/board`, `/tasks`, `/newtask` | A task can be in Backlog, Ready, Claimed, In Progress, Review, Done, Blocked, Cancelled or Needs Planning. A completed run may still await Apply. |
| **Questions** | TUI question dialog, `ask_user` | The user or coordinator answers a question. A task can proceed when all blockers clear. |
| **Remove from list** | `DELETE /api/workspace?id=…` | Removes the registry entry. The repository, conversations, tasks and `.conclave/` stay on disk. |
| **Delete project** | `POST /api/workspace/trash` | Move `.conclave/` or the whole project folder to the server's Trash. |
| **For this project / Global profile** | `/api/config/profile` | Save a project override or edit a shared profile. **Global default profile** independently selects the fallback. |
| **Usage by run** | `/usage?group=runs` within a workspace | Inspect tasks, attempts, models, timings and retries for a run. |

## Headless commands

- `conclave run` / `conclave run -p <profile> "prompt"` runs a single headless
  Chat/Build turn. It does not create a Team plan or start the Board queue.
- `conclave serve` hosts the Web UI and API; it does not need a browser to
  apply changes.
- `conclave metrics export` writes anonymized local metrics without a model
  server; `conclave bench collect` exports A/B observations from workspace
  runs and `conclave bench report --input observations.json` analyzes them.

## Compatibility

- Workspace URLs use `/workspaces/<slug>/...` (and `/w/<workspace-id>/...`
  bookmarks); legacy `?workspace=` and `/conclave/<session>` URLs are no
  longer supported.
- TUI `/mode build` and `/mode conclave` remain the internal names shown in
  `/help`; Web uses Chat/Team labels for the same modes.
- `review_results` is the single batch review tool; separate
  `approve_result`/`reject_result` tools were removed.
- Worker/Board logs and full task details are available on demand; the
  transcript endpoint returns only the active conversation page.
