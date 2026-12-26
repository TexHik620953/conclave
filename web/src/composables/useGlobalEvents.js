import { connectGlobalEvents } from '../api'
import { store, toast } from '../store'

// Cross-workspace notifications for other workspaces' questions, board
// updates and run phase changes, without duplicating the open workspace's
// in-page event stream.
export function useGlobalEvents({ globalConfigOpen, isNavigating, scheduleRecentReload }) {
  function handleGlobalEvent(ev) {
    if (!ev || !ev.workspace_id) return
    if (store.workspace && ev.workspace_id === store.workspace.id) return
    const source = store.workspaceNames[ev.workspace_id] || ev.workspace_id
    const notify = (msg) => toast(msg, 'info', source)
    if (ev.type === 'question.created' || ev.type === 'question.escalated') notify('new question: ' + (ev.text || 'agent needs input'))
    else if (ev.type === 'board.changed' || ev.type === 'task.finished') notify(ev.text || 'task updated')
    else if (ev.type === 'run.phase_changed') { const p = ev.payload?.phase; if (p === 'completed' || p === 'failed') notify('run ' + p) }
    scheduleRecentReload(() => !store.workspace && !globalConfigOpen.value && !isNavigating())
  }

  function connect() {
    return connectGlobalEvents(handleGlobalEvent)
  }

  return { handleGlobalEvent, connect }
}
