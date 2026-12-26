# Terminology and command boundaries

Conclave keeps a few historical identifiers for compatibility with stored
sessions, URLs and TUI commands. The Web UI uses the clearer Chat/Team names.

  Visible Web label   TUI command / legacy name   Internal mode / id   Meaning and boundary  
 --- --- --- --- 
  **Chat** · **Act**   Build mode, `/mode build`   `mode=build`, `plan_only=false`   One coding agent with file, shell, git and web tools. Its transcript is `state.session.messages` / `/api/transcript`.  
  **Chat** · **Plan**   Read-only Plan mode, `/plan`   `mode=build`, `plan_only=true`   The same Chat turn with read-only tools and Plan instructions; it does not edit files.  
  **Team**   Conclave mode, `/mode conclave` (older links `/conclave/…`)   `mode=conclave`, `run_*`, `master` / `master-review`   A coordinator plans a task DAG; workers run on the persistent Board. The Team transcript is the coordinator conversation, not a worker log.  
  **Approve & start**   `/approve`   `pending_plan` → approved plan   Sends the reviewed plan to the Board and starts workers. The user must approve explicitly; `submit_plan` alone does not start work.  
  **Pause run** / **Resume run**   `/pause` / `/resume`   `RunPaused`   Pauses the Team watcher/queue; Resume continues the same run from worktrees, checkpoints and the existing plan.  
  **Retry review**   `/resume` after a failed review or `Retry review` action in Web   `RetryReview`   Restarts coordinator review for a failed/paused Team run and starts the queue for Ready work. It does not silently approve Review tasks.  
  **Start queue** / **Pause queue**   `/queue start`, `/queue pause`, `/queue status`   `queue running`   The project-wide Board queue claims Ready tasks (manual and Team tasks) within worker/provider slots. A Team run reuses this queue for its batch.  
  **Preview & apply**   `/apply`, `/apply confirm [unverified]`, `/apply reverify`   `Apply` / `Reverify`   Explicitly merges the verified integration branch into the target branch using the previewed SHAs. It is available only after a completed/validated run; unverified results need explicit confirmation.  
  **Board** task statuses   `/board`, `/tasks`, `/newtask`   `backlog`, `ready`, `claimed`, `in_progress`, `review`, `done`, `blocked`, `cancelled`, `needs_planning`   Board status is the source of truth for tasks; `Review` is a task awaiting a decision, while `Completed` is a whole run state.  
  **Questions**   TUI question dialog / `ask_user` tool   question set `pending_answer`, `pending_master`, `answered`   Questions ask the user or coordinator for input; answering a task question unblocks the linked task.  
  **Remove from list**   Workspace picker removal (historically **Forget**)   `DELETE /api/workspace?mode=forget`   Removes the workspace from this server's registry only. Files, Git repositories, conversations, tasks and `.conclave/` data stay on disk.  
  **Retry / Regenerate / Continue** in Chat   `/compact`, session actions   `last_message_id`, `session_version`   Chat-only recovery/continuation operations on the active Chat transcript; Team recovery is driven by the run phase instead.  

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
