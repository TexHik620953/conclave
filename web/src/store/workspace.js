import {
  store, runtime, toast, api, connectEvents, readSignal, queueJob, clearWatchdog, clearJobs,
  resetTranscriptState, applyPayload, inlineTranscript, setWatchdogRefresh,
} from './core.js'
import { refreshTranscript, scheduleTranscriptRefresh } from './transcript.js'
import { scheduleBoardRefresh, refreshBoard } from './board.js'
import { createEventHandler } from './events.js'

export async function openWorkspace(path, create, view = 'chat', mode = '') {
  const version = ++runtime.workspaceVersion
  let payload = await api.openWorkspace(path, create)
  if (version !== runtime.workspaceVersion) return
  // Resolve a direct Chat / Team shortcut before rendering or pushing the URL.
  if (mode && mode !== payload.state.session.mode) {
    payload = await api.openSession(payload.workspace.id, '', mode)
    if (version !== runtime.workspaceVersion) return
    if (payload.missing) throw new Error('Conversation not found. Open the workspace to choose a conversation.')
  }
  closeWorkspace()
  store.workspace = payload.workspace
  store.view = view
  applyPayload(payload, true)
  const openedVersion = runtime.workspaceVersion
  await refreshTranscript(true)
  if (openedVersion !== runtime.workspaceVersion) return
  let opened = false
  store._disconnect = connectEvents(store.workspace.id, handleEvent, connected => {
    store.connected = connected
    if (connected) {
      if (opened || store.busy) resyncWorkspace('reconnect')
      opened = true
    }
  })
  return payload
}

export function closeWorkspace() {
  runtime.workspaceVersion++
  runtime.stateVersion++
  runtime.boardVersion++
  clearWatchdog()
  clearJobs()
  if (runtime.workspaceAbort) runtime.workspaceAbort.abort()
  runtime.workspaceAbort = typeof AbortController !== 'undefined' ? new AbortController() : null
  runtime.stateResetFlag = false
  runtime.transcriptKey = ''
  if (store._disconnect) store._disconnect()
  store._disconnect = null
  store.workspace = null
  store.view = 'chat'
  store.state = null
  store.chat = []
  resetTranscriptState()
  store.sessions = []
  store.board = { tasks: [], project: null, queue: { running: false, active: 0 } }
  store.logsOpen = false
  store.requestStartedAt = 0
  store.lastError = ''
  store.compacting = false
  store.pendingQuestion = null
  store.conclave = null
  store.pendingTeamAction = null
  store.reconcile = null
  store.openTaskId = ''
  store.openQuestionId = ''
  store.boardFilter = ''
  store.boardRun = ''
  store.projectBindingOpen = false
  store.projectBindingBusy = false
  store.busy = false
  store.phase = ''
  store.connected = false
  store.usageRevision = 0
  store.usageGroup = 'models'
  store.usageDays = ''
  store.questionsRevision = 0
  store.resources = {}
  store.serverGeneration = ''
  store.lastEventSeq = 0
  for (const key of Object.keys(store.stale)) store.stale[key] = false
}

export function scheduleStateRefresh({ resetChat = false, immediate = false } = {}) {
  if (!store.workspace) return Promise.resolve()
  if (resetChat) runtime.stateResetFlag = true
  const requestToken = ++runtime.stateVersion
  return queueJob('state', async version => {
    const wsId = store.workspace?.id
    if (!wsId) return
    const reset = runtime.stateResetFlag
    runtime.stateResetFlag = false
    try {
      const payload = await api.state(wsId, { signal: readSignal() })
      if (version !== runtime.workspaceVersion || store.workspace?.id !== wsId || requestToken !== runtime.stateVersion) return
      store.stale.state = false
      const previousKey = store.state?.session ? `${store.state.session.id}:${store.state.session.mode}` : ''
      const previousLast = store.state?.session?.last_message_id
      applyPayload(payload, reset)
      const next = store.state?.session
      if (!inlineTranscript(next)) {
        const nextKey = next ? `${next.id}:${next.mode}` : ''
        if (reset || nextKey !== previousKey) await refreshTranscript(true)
        else if (next?.last_message_id && next.last_message_id !== store.transcriptLastMessageId && next.last_message_id !== previousLast) scheduleTranscriptRefresh(false)
      }
    } catch (e) {
      if (version === runtime.workspaceVersion && e?.name !== 'AbortError') store.stale.state = true
    }
  }, { immediate, delay: 150 })
}

export async function refreshState(resetChat = false) {
  if (!store.workspace) return
  if (resetChat) {
    await scheduleStateRefresh({ resetChat: true, immediate: true })
    return
  }
  await scheduleStateRefresh({ resetChat: false, immediate: true })
}

export const handleEvent = createEventHandler({ scheduleStateRefresh, scheduleBoardRefresh, resyncWorkspace })

export function resyncWorkspace() {
  if (!store.workspace) return
  store.resyncRevision++
  scheduleStateRefresh({ resetChat: false, immediate: true })
  if (store.view === 'board') scheduleBoardRefresh(true)
  if (store.view === 'chat') refreshTranscript(true)
}

export function retryStaleResources() {
  if (!store.workspace) return
  for (const key of Object.keys(store.stale)) store.stale[key] = false
  resyncWorkspace()
}

if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && store.workspace) resyncWorkspace()
  })
}

export async function bindProject(projectId = '', create = false) {
  if (!store.workspace || store.projectBindingBusy) return false
  store.projectBindingBusy = true
  try {
    const payload = await api.bindProject(store.workspace.id, projectId, create)
    applyPayload(payload, false)
    store.projectBindingOpen = false
    toast(create ? 'Created a new project for this folder' : 'Project history linked to this folder')
    await refreshBoard().catch(() => {})
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  } finally {
    store.projectBindingBusy = false
  }
}

setWatchdogRefresh(refreshState)
