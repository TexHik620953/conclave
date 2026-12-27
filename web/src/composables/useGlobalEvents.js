import { connectGlobalEvents } from '../api.js'
import { store, toast } from '../store.js'
import { notifyAttempt } from '../store/core.js'

// Cross-workspace notifications for other workspaces' questions, board
// updates and run phase changes, without duplicating the open workspace's
// in-page event stream.
export function useGlobalEvents({ globalConfigOpen, isNavigating, scheduleRecentReload }) {
  function handleGlobalEvent(ev) {
    if (!ev || !ev.workspace_id) return
    if (store.workspace && ev.workspace_id === store.workspace.id) return
    const source = store.workspaceNames[ev.workspace_id] || ev.workspace_id
    if (ev.type === 'question.created' || ev.type === 'question.escalated') toast('New question: ' + (ev.text || 'An agent needs input.'), 'question', source)
    else if (ev.type === 'task.finished') notifyAttempt(ev, source)
    else if (ev.type === 'run.phase_changed') {
      if (ev.payload?.phase === 'completed') toast('Team run completed', 'success', source)
      if (ev.payload?.phase === 'failed') toast('Team run failed', 'error', source)
    }
    scheduleRecentReload(() => !store.workspace && !globalConfigOpen.value && !isNavigating())
  }

  function connect(onStatus) {
    let opened = false
    return connectGlobalEvents(handleGlobalEvent, connected => {
      onStatus?.(connected)
      if (connected && opened) scheduleRecentReload(() => !store.workspace && !globalConfigOpen.value && !isNavigating())
      if (connected) opened = true
    })
  }

  return { handleGlobalEvent, connect }
}
