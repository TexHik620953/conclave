import { reactive } from 'vue'
import { api, connectEvents } from './api.js'

export const store = reactive({
  workspace: null,
  state: null,
  models: [],
  providers: [],
  sessions: [],
  profile: null,
  profileName: '',
  profiles: [],
  counters: { board: 0, questions: 0, agents: 0 },
  board: { tasks: [], project: null, queue: { running: false, active: 0 } },
  conclave: null,
  reconcile: null,
  view: 'chat',
  configTab: 'profiles',
  openTaskId: '',
  openQuestionId: '',
  boardFilter: '',
  boardRun: '',
  projectBindingOpen: false,
  projectBindingBusy: false,
  chat: [],
  ledger: { by_model: {}, by_agent: {} },
  busy: false,
  phase: '',
  requestStartedAt: 0,
  lastEventAt: 0,
  lastError: '',
  compacting: false,
  pendingQuestion: null,
  toasts: [],
  connected: false,
  logs: [],
  logsOpen: false,
  globalDisconnect: null,
  workspaceNames: {},
  usageRevision: 0,
  questionsRevision: 0,
  _watchdog: null,
  _disconnect: null,
})

export function toast(message, kind = 'info', source = '') {
  const id = Math.random().toString(36).slice(2)
  store.toasts.push({ id, message, kind, source })
  setTimeout(() => { store.toasts = store.toasts.filter(t => t.id !== id) }, 4500)
}

function clearWatchdog() {
  if (store._watchdog) { clearTimeout(store._watchdog); store._watchdog = null }
}
function armWatchdog() {
  clearWatchdog()
  store._watchdog = setTimeout(async () => {
    if (!store.busy) return
    // Recover a missed terminal event without cancelling work on the server.
    try { await refreshState(false) } catch { if (store.busy) armWatchdog() }
  }, 15000)
}

function messageToChat(m, index) {
  if (!m || !m.role) return null
  if (m.role === 'user') return { kind: 'user', content: m.content, created: m.created_at, messageIndex: index }
  if (m.role === 'assistant' && (m.content || m.reasoning)) return { kind: 'assistant', content: m.content, reasoning: m.reasoning || '', created: m.created_at, streaming: false, messageIndex: index }
  return null
}

export function syncChat() {
  if (!store.state) return
  const messages = store.state.session.mode === 'conclave'
    ? (store.state.session.conclave_messages || [])
    : (store.state.session.messages || [])
  const out = []
  const toolMap = new Map()
  messages.forEach((m, index) => {
    const simple = messageToChat(m, index)
    if (simple) out.push(simple)
    if (m.role === 'assistant') {
      for (const tc of (m.tool_calls || [])) {
        const entry = { kind: 'tool', id: tc.id, name: tc.name, args: tc.arguments || '', content: '', status: 'running' }
        out.push(entry); toolMap.set(tc.id, entry)
      }
    } else if (m.role === 'tool') {
      let entry = toolMap.get(m.tool_call_id)
      if (!entry) { entry = { kind: 'tool', id: m.tool_call_id, name: m.name || 'tool', args: '', content: '', status: 'done' }; out.push(entry); toolMap.set(m.tool_call_id, entry) }
      entry.content = m.content || ''
      entry.status = (m.content || '').startsWith('ERROR:') ? 'failed' : 'done'
    }
  })
  store.chat = out
  store.ledger = store.state.session.ledger || { by_model: {}, by_agent: {} }
}

export const chatDrafts = reactive(new Map())
let workspaceVersion = 0
let stateVersion = 0
let boardVersion = 0

export function applyPayload(payload, resetChat = true) {
  if (payload.workspace.id !== store.workspace?.id) return
  stateVersion++
  if (store.state?.session?.id !== payload.state?.session?.id ||
      store.state?.session?.mode !== payload.state?.session?.mode) {
    store.lastError = ''
    store.pendingQuestion = null
    resetChat = true
  }
  if (!payload.state?.busy && payload.state?.session?.mode === 'build' &&
      store.state?.session?.messages?.at(-1)?.id !== payload.state.session.messages?.at(-1)?.id) resetChat = true
  store.workspace = payload.workspace
  store.state = payload.state
  store.models = payload.models || []
  store.providers = payload.providers || []
  store.sessions = payload.sessions || []
  store.profile = payload.profile || null
  store.profileName = payload.profile_name || payload.state?.profile_name || ''
  store.profiles = payload.profiles || []
  store.counters = payload.counters || store.counters
  store.conclave = payload.conclave || null
  store.reconcile = payload.reconcile || null
  store.pendingQuestion = payload.pending_question || null
  store.ledger = payload.state?.session?.ledger || store.ledger
  if (resetChat || (store.busy && !payload.state?.busy)) syncChat()
  store.busy = !!payload.state?.busy
  if (store.busy) armWatchdog()
  else { clearWatchdog(); store.phase = ''; store.requestStartedAt = 0 }
  if (store.busy && !store.requestStartedAt) store.requestStartedAt = Date.now()
}

export async function openWorkspace(path, create, view = 'chat') {
  const version = ++workspaceVersion
  const payload = await api.openWorkspace(path, create)
  if (version !== workspaceVersion) return
  closeWorkspace()
  store.workspace = payload.workspace
  store.view = view
  applyPayload(payload, true)
  let opened = false
  store._disconnect = connectEvents(store.workspace.id, handleEvent, connected => {
    store.connected = connected
    if (connected && (opened || store.busy)) refreshState(false).catch(() => {})
    if (connected) opened = true
  })
  return payload
}

export function closeWorkspace() {
  workspaceVersion++
  stateVersion++
  boardVersion++
  clearWatchdog()
  if (store._disconnect) store._disconnect()
  store._disconnect = null
  store.workspace = null
  store.view = 'chat'
  store.state = null
  store.chat = []
  store.sessions = []
  store.board = { tasks: [], project: null, queue: { running: false, active: 0 } }
  store.logsOpen = false
  store.requestStartedAt = 0
  store.lastError = ''
  store.compacting = false
  store.pendingQuestion = null
  store.conclave = null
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
  store.questionsRevision = 0
}

export async function refreshState(resetChat = false) {
  if (!store.workspace) return
  const version = ++stateVersion
  const payload = await api.state(store.workspace.id)
  if (version === stateVersion) applyPayload(payload, resetChat)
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

export async function refreshBoard() {
  if (!store.workspace) return
  const version = ++boardVersion
  const data = await api.board(store.workspace.id)
  if (version !== boardVersion) return
  data.tasks = data.tasks || []
  store.board = data
}

export async function sendMessage(text) {
  if (!store.workspace || !text.trim() || store.busy || store.compacting) return false
  stateVersion++
  store.busy = true
  store.phase = 'waiting for model…'
  store.lastError = ''
  store.requestStartedAt = Date.now()
  store.lastEventAt = Date.now()
  armWatchdog()
  const pending = { kind: 'user', content: text }
  store.chat.push(pending)
  const version = workspaceVersion
  try { await api.send(store.workspace.id, text, store.state?.session); return true }
  catch (e) {
    if (version !== workspaceVersion) return false
    const index = store.chat.indexOf(pending)
    if (index >= 0) store.chat.splice(index, 1)
    clearWatchdog(); store.busy = false; store.phase = ''
    toast(e.message, 'error')
    await refreshState(true).catch(() => {})
    return false
  }
}

function streamEntry(agentId) {
  return store.chat.findIndex(e => e.kind === 'assistant' && e.agentId === agentId && e.streaming)
}

export function modelErrorMessage(text = '') {
  if (/(?:127\.0\.0\.1|localhost|\[::1\]):11434\b/i.test(text) && /connection refused|actively refused|ECONNREFUSED/i.test(text)) {
    return 'Cannot reach Ollama on port 11434. Start Ollama on the Conclave server, then retry.'
  }
  return text
}

function isCancellation(text = '') {
  const t = String(text).toLowerCase()
  return t.includes('context canceled') || t.includes('context cancelled')
}

function handleEvent(ev) {
  if (['usage.updated', 'workspace.finished', 'task.finished', 'queue.changed', 'board.changed', 'run.phase_changed'].includes(ev.type)) {
    store.usageRevision++
  }
  if (ev.type?.startsWith('question.')) store.questionsRevision++
  if (ev.session_id && ev.session_id !== store.state?.session?.id &&
      /^(assistant\.|tool[s]?\.|agent\.|usage\.updated|session\.error)/.test(ev.type)) return
  if (!ev.agent_id && ev.type?.startsWith('assistant.')) ev.agent_id = 'main'
  store.lastEventAt = Date.now()
  if (store.busy) armWatchdog()
  const chatAgent = !ev.agent_id || ['main', 'master', 'master-review'].includes(ev.agent_id)
  switch (ev.type) {
    case 'assistant.started':
      if (!chatAgent) return
      store.phase = 'thinking…'
      store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true })
      break
    case 'assistant.reasoning':
      if (!chatAgent) return
      store.phase = 'thinking…'
      let ri = streamEntry(ev.agent_id || 'main')
      if (ri < 0) { store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true }); ri = store.chat.length - 1 }
      store.chat[ri].reasoning += ev.text || ''
      break
    case 'assistant.delta':
      if (!chatAgent) return
      store.phase = 'streaming…'
      let si = streamEntry(ev.agent_id || 'main')
      if (si < 0) { store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true }); si = store.chat.length - 1 }
      store.chat[si].content += ev.text || ''
      break
    case 'assistant.completed':
      if (!chatAgent) return
      {
        const p = ev.payload || {}
        const i = streamEntry(ev.agent_id || 'main')
        if (i >= 0) { store.chat[i].content = p.content || store.chat[i].content; store.chat[i].reasoning = p.reasoning || store.chat[i].reasoning; store.chat[i].streaming = false }
      }
      break
    case 'tool.started': {
      if (!chatAgent) return
      const call = ev.payload?.call
      if (!call) return
      store.phase = 'running ' + call.name + '…'
      store.chat.push({ kind: 'tool', id: call.id, name: call.name, args: call.arguments || '', content: '', status: 'running', batchId: ev.payload?.batch_id || '' })
      break
    }
    case 'tools.batch.started':
      if (chatAgent) store.phase = `running ${ev.payload?.calls?.length || 0} tools…`
      break
    case 'tool.running':
      if (chatAgent) store.phase = `running ${ev.payload?.name || 'tool'}… ${ev.payload?.elapsed_seconds || 0}s`
      break
    case 'tool.completed':
    case 'tool.failed': {
      if (!chatAgent) return
      const id = ev.payload?.call_id
      const entry = store.chat.find(e => e.kind === 'tool' && e.id === id)
      if (entry) { entry.content = ev.text || ''; entry.status = ev.type === 'tool.failed' ? 'failed' : 'done' }
      break
    }
    case 'usage.updated': {
      const r = ev.payload
      if (r && r.provider) {
        store.ledger.by_model ??= {}
        const key = r.provider + '/' + r.model
        const m = store.ledger.by_model[key] || { provider: r.provider, model: r.model, input_tokens: 0, output_tokens: 0, requests: 0 }
        m.input_tokens += r.input_tokens || 0; m.output_tokens += r.output_tokens || 0; m.requests += r.requests || 0
        m.last_context = r.last_context || m.last_context; m.context_window = r.context_window || m.context_window
        store.ledger.by_model[key] = m
      }
      break
    }
    case 'agent.started':
      if (ev.agent_id === 'main') { store.busy = true; armWatchdog() }
      if (ev.agent_id === 'master' || ev.agent_id === 'master-review') { store.busy = true; store.phase = 'Coordinator is thinking…'; store.requestStartedAt = Date.now(); armWatchdog() }
      break
    case 'agent.finished':
      if (ev.agent_id === 'master' || ev.agent_id === 'master-review') refreshState(true).catch(() => {})
      break
    case 'workspace.finished':
      if (ev.session_id && ev.session_id !== store.state?.session?.id) break
      store.pendingQuestion = null
      if (ev.text && (!isCancellation(ev.text) || ev.text.includes('save response:'))) store.lastError = ev.text
      refreshState(true).catch(() => { if (store.busy) armWatchdog() })
      break
    case 'agent.error':
      if (ev.agent_id === 'main') break // wait for the saved turn
      if (!ev.agent_id || ['main', 'master', 'master-review'].includes(ev.agent_id)) {
        clearWatchdog(); store.busy = false; store.phase = ''; store.lastError = ev.text || 'agent error'; toast(modelErrorMessage(store.lastError), 'error'); setTimeout(() => refreshState(true), 400)
      }
      break
    case 'agent.cancelled':
      break
    case 'session.error':
      break // workspace.finished follows after persistence and releases the composer
    case 'run.error':
      if (isCancellation(ev.text)) { clearWatchdog(); store.busy = false; store.phase = ''; break }
      clearWatchdog(); store.busy = false; store.phase = ''; store.lastError = ev.text || 'agent error'; toast(modelErrorMessage(store.lastError), 'error'); setTimeout(() => refreshState(true), 400)
      break
    case 'queue.changed':
      refreshState(false).catch(() => {})
      if (store.view === 'board') refreshBoard()
      break
    case 'board.changed':
    case 'task.finished':
      toast(ev.text || 'board updated')
      if (store.view === 'board') refreshBoard()
      refreshState(false).catch(() => {})
      break
    case 'question.created':
      if (!ev.task_id && ev.payload?.id && ev.session_id && ev.session_id === store.state?.session?.id) {
        store.pendingQuestion = ev.payload
      }
      refreshState(false).catch(() => {})
      break
    case 'question.escalated':
      refreshState(false).catch(() => {})
      break
    case 'question.answered':
    case 'question.deleted':
      if (!ev.payload?.id || !store.pendingQuestion || ev.payload.id === store.pendingQuestion.id) store.pendingQuestion = null
      refreshState(false).catch(() => {})
      break
    case 'plan.ready':
      toast('Team plan is ready for approval')
      if (store.state) refreshState(true).catch(() => {})
      break
    case 'run.phase_changed':
      if (store.view === 'board') refreshBoard().catch(() => {})
      if (ev.payload?.phase === 'paused' || ev.payload?.phase === 'cancelled') store.lastError = ''
      if (store.state) refreshState(!store.busy).catch(() => {})
      break
    case 'job.finished':
      toast(ev.text || 'background job finished')
      break
  }
}

export async function answerQuestion(id, answers) {
  if (!store.workspace || !id) return false
  try {
    await api.answerQuestions(store.workspace.id, id, answers)
    await refreshState(false).catch(() => {})
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  }
}

export async function cancelRequest() {
  if (!store.workspace || !store.busy || store.phase === 'Stopping…') return
  const version = workspaceVersion
  const previous = store.phase
  store.phase = 'Stopping…'
  try { await api.cancel(store.workspace.id, store.state.session) }
  catch (e) {
    if (version === workspaceVersion) {
      if (store.busy) store.phase = previous
      toast(e.message, 'error')
    }
    return
  }
  if (version === workspaceVersion) await refreshState(false).catch(() => {})
}

export async function continueChat() {
  return resumeTurn(null)
}

export async function regenerate(index = -1) {
  return resumeTurn(index)
}

async function resumeTurn(index) {
  if (!store.workspace || store.busy || store.compacting) return
  const version = workspaceVersion
  const session = store.state.session
  const previous = store.chat
  stateVersion++
  if (index !== null && previous.at(-1)?.kind === 'assistant') {
    store.chat = previous.slice(0, -1)
  }
  store.busy = true
  store.phase = index === null ? 'continuing…' : 'waiting for model…'
  store.lastError = ''
  store.requestStartedAt = Date.now()
  armWatchdog()
  try {
    if (index === null) await api.continueChat(store.workspace.id, session)
    else await api.regenerate(store.workspace.id, index, session)
  } catch (e) {
    if (version !== workspaceVersion || store.state?.session?.id !== session.id) return
    clearWatchdog()
    store.chat = previous
    store.busy = false
    store.phase = ''
    store.lastError = e.message
    await refreshState(true).catch(() => {})
  }
}

export async function revertTo(index, text = '') {
  if (!store.workspace || store.busy || store.compacting) return false
  const version = workspaceVersion
  try {
    const payload = await api.revert(store.workspace.id, index, store.state.session)
    if (version !== workspaceVersion) return false
    store.lastError = ''
    applyPayload(payload, true)
    const session = payload.state?.session
    if (session?.id && text) chatDrafts.set(`${store.workspace.id}:${session.id}:${session.mode}`, text)
    toast('Prompt moved to input')
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  }
}
export async function forkAt(index) {
  if (!store.workspace || store.busy || store.compacting || !Number.isInteger(index)) return
  const version = workspaceVersion
  try {
    const payload = await api.fork(store.workspace.id, index + 1, store.state.session)
    if (version !== workspaceVersion) return
    applyPayload(payload, true)
    toast('Conversation forked')
  } catch (e) { toast(e.message, 'error') }
}

async function updateChatSetting(action, value) {
  const version = workspaceVersion
  const session = store.state?.session
  if (!session || store.busy || store.compacting) return false
  try {
    const payload = await action(store.workspace.id, value, session)
    if (version !== workspaceVersion || store.state?.session?.id !== session.id || store.state.session.mode !== session.mode) return false
    applyPayload(payload, false)
    return true
  } catch (e) {
    if (version === workspaceVersion) toast(e.message, 'error')
    return false
  }
}
export const switchModel = model => updateChatSetting(api.setModel, model)
export const switchEffort = effort => updateChatSetting(api.setEffort, effort)
export const switchPlanOnly = value => updateChatSetting(api.setPlanOnly, value)
export async function switchProfile(profile) {
  try { applyPayload(await api.setProfile(store.workspace.id, profile), false); toast('profile: ' + profile); return true } catch (e) { toast(e.message, 'error'); return false }
}
export async function newSession(mode = store.state?.session?.mode) {
  const session = store.state?.session
  // An unsent draft already is a new chat: keep its id and input instead of
  // minting another empty session.
  const draft = session && !store.sessions.some(s => s.id === session.id) &&
    !(session.messages?.length) && !(session.conclave_messages?.length)
  if (draft && session.mode === mode) {
    window.dispatchEvent(new CustomEvent('conclave-focus-composer'))
    return
  }
  const version = workspaceVersion
  try {
    const payload = await api.newSession(store.workspace.id, mode)
    if (version === workspaceVersion) applyPayload(payload, true)
  } catch (e) { toast(e.message, 'error') }
}
export async function sendToTeam(text) {
  if (store.busy || !text?.trim() || store.state?.session?.mode !== 'build') return
  const version = workspaceVersion
  const source = store.state.session.id
  try {
    const payload = await api.newSession(store.workspace.id, 'conclave', source)
    if (version !== workspaceVersion) return
    const key = `${store.workspace.id}:${payload.state.session.id}:conclave`
    chatDrafts.set(key, text)
    applyPayload(payload, true)
  } catch (e) { toast(e.message, 'error') }
}

export async function openSession(id, mode) {
  try {
    const version = workspaceVersion
    const payload = await api.openSession(store.workspace.id, id, mode)
    if (version !== workspaceVersion) return false
    if (payload?.missing) {
      toast('Conversation not found. The current conversation is unchanged.', 'error')
      return false
    }
    applyPayload(payload, true)
    return true
  } catch (e) {
    // A route can point at a draft that vanished after a server restart.
    if (!/not found/i.test(e.message)) toast(e.message, 'error')
    return false
  }
}
export async function renameSession(id, title) {
  if (!id || !title.trim()) return false
  try {
    applyPayload(await api.renameSession(store.workspace.id, id, title.trim()), false)
    return true
  } catch (e) {
    // A draft chat that was never sent lives only in server memory; falling
    // back to the previous session is expected after a restart.
    if (!/not found/i.test(e.message)) toast(e.message, 'error')
    return false
  }
}
export async function deleteSession(id) {
  if (!id) return false
  try {
    const key = `${store.workspace.id}:${id}`
    applyPayload(await api.deleteSession(store.workspace.id, id), true)
    for (const mode of ['build', 'conclave']) chatDrafts.delete(`${key}:${mode}`)
    return true
  }
  catch (e) { toast(e.message, 'error'); return false }
}
export async function compactSession() {
  if (!store.workspace || store.busy || store.compacting) return
  if ((store.state?.session?.messages?.length || 0) < 4) {
    toast('Compaction becomes available after at least 4 messages', 'error')
    return
  }
  const version = workspaceVersion
  store.compacting = true
  try {
    const payload = await api.compact(store.workspace.id, store.state.session)
    if (version !== workspaceVersion) return
    store.lastError = ''
    applyPayload(payload, true)
    toast('Context compacted')
  } catch (e) {
    if (version === workspaceVersion) toast(e.message, 'error')
  } finally {
    if (version === workspaceVersion) store.compacting = false
  }
}
export async function clearWorkspace(mode) {
  try {
    const data = await api.clearWorkspace(store.workspace.id, mode)
    if (mode === 'all') { closeWorkspace(); return }
    applyPayload(data, true); toast('workspace data cleared')
  } catch (e) { toast(e.message, 'error') }
}
export async function openLogs() {
  try { store.logs = (await api.logs()).logs || []; store.logsOpen = true } catch (e) { toast(e.message, 'error') }
}
export async function conclaveAction(action) {
  try {
    const payload = await api.conclave(store.workspace.id, action, store.conclave?.run?.id)
    applyPayload(payload, false)
    const label = { approve: 'Plan approved', pause: 'Run paused', resume: 'Run resumed', cancel: 'Run cancelled', retry_review: 'Review restarted', reverify: 'Verification refreshed' }[action] || 'Team action applied'
    toast(label)
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  }
}
