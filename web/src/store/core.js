import { reactive } from 'vue'
import { api, connectEvents } from '../api.js'

export { api, connectEvents }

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
  pendingTeamAction: null,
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
  notifications: [],
  connected: false,
  logsOpen: false,
  globalDisconnect: null,
  workspaceNames: {},
  usageRevision: 0,
  usageGroup: 'models',
  usageDays: '',
  questionsRevision: 0,
  resyncRevision: 0,
  transcriptMessages: [],
  transcriptOffset: 0,
  transcriptTotal: 0,
  transcriptHasOlder: false,
  transcriptNextBefore: null,
  transcriptLastMessageId: '',
  transcriptLoading: false,
  transcriptLoadingOlder: false,
  resources: {},
  serverGeneration: '',
  stale: { state: false, board: false, transcript: false, questions: false, usage: false, agents: false },
  lastEventSeq: 0,
  _watchdog: null,
  _disconnect: null,
})

// Shared mutable runtime bookkeeping for request versions, queued jobs and the
// workspace abort controller. Resource modules import this object explicitly
// instead of relying on hidden module-level state in the facade.
export const runtime = {
  workspaceVersion: 0,
  stateVersion: 0,
  boardVersion: 0,
  transcriptKey: '',
  stateResetFlag: false,
  transcriptToken: 0,
  jobs: {},
  workspaceAbort: typeof AbortController !== 'undefined' ? new AbortController() : null,
}

export function readSignal() { return runtime.workspaceAbort?.signal }
export function chatSignal() { return runtime.workspaceAbort?.signal }

export const chatDrafts = reactive(new Map())

let noticeId = 0
export function toast(message, kind = 'info', source = store.workspace?.project?.name || '') {
  if (!message) return
  const duplicate = store.toasts.find(n => n.kind === kind && n.message === message && n.source === source)
  const notice = { id: duplicate?.id ?? ++noticeId, count: (duplicate?.count || 0) + 1, time: Date.now(), message, kind, source }
  const recent = items => [notice, ...items.filter(n => n.id !== notice.id)]
  store.notifications = recent(store.notifications).slice(0, 30)
  store.toasts = recent(store.toasts).slice(0, 3)
}

export function notifyAttempt(ev, source) {
  const { outcome, status } = ev.payload || {}
  if (outcome === 'cancelled' || status === 'ready') return
  if (outcome === 'failed') {
    toast(`${ev.task_id} · ${status === 'blocked' ? 'Blocked' : 'Returned to backlog'}. Check the execution logs.`, 'error', source)
  } else {
    toast(ev.text || `${ev.task_id} is ready for review`, 'success', source)
  }
}

export function clearWatchdog() {
  if (store._watchdog) { clearTimeout(store._watchdog); store._watchdog = null }
}
let watchdogRefresh = null
export function setWatchdogRefresh(fn) { watchdogRefresh = fn }
export function armWatchdog() {
  clearWatchdog()
  store._watchdog = setTimeout(async () => {
    if (!store.busy) return
    // Recover a missed terminal event without cancelling work on the server.
    try { if (watchdogRefresh) await watchdogRefresh(false); else throw new Error('watchdog unavailable') } catch { if (store.busy) armWatchdog() }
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
  const messages = store.transcriptMessages || []
  const base = store.transcriptOffset || 0
  const out = []
  const toolMap = new Map()
  messages.forEach((m, localIndex) => {
    const index = base + localIndex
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

export function queueJob(name, runner, { immediate = false, delay = 150 } = {}) {
  const job = runtime.jobs[name] ||= { timer: null, running: null, pending: false, pendingImmediate: false, waiters: [], runner: null }
  job.runner = runner
  const promise = new Promise(resolve => job.waiters.push(resolve))
  const launch = (imm) => {
    if (job.running) {
      job.pending = true
      if (imm) job.pendingImmediate = true
      return
    }
    clearTimeout(job.timer)
    job.timer = null
    const token = {}
    job.running = token
    const version = runtime.workspaceVersion
    Promise.resolve().then(() => job.runner(version)).catch(() => {}).finally(() => {
      if (runtime.jobs[name] !== job || job.running !== token) return
      job.running = null
      if (job.pending && version === runtime.workspaceVersion) {
        const nextImmediate = job.pendingImmediate
        job.pending = false
        job.pendingImmediate = false
        launch(nextImmediate)
        return
      }
      job.pending = false
      job.pendingImmediate = false
      for (const resolve of job.waiters.splice(0)) resolve()
    })
  }
  if (immediate) launch(true)
  else if (job.running) job.pending = true
  else if (!job.timer) job.timer = setTimeout(() => { job.timer = null; launch(false) }, delay)
  return promise
}

export function clearJobs() {
  for (const job of Object.values(runtime.jobs)) {
    if (job.timer) clearTimeout(job.timer)
    for (const resolve of job.waiters.splice(0)) resolve()
  }
  runtime.jobs = {}
}

export function resetTranscriptState() {
  store.transcriptMessages = []
  store.transcriptOffset = 0
  store.transcriptTotal = 0
  store.transcriptHasOlder = false
  store.transcriptNextBefore = null
  store.transcriptLastMessageId = ''
  store.transcriptLoading = false
  store.transcriptLoadingOlder = false
  store.chat = []
}

export function setInlineTranscript(messages) {
  store.transcriptMessages = messages
  store.transcriptOffset = 0
  store.transcriptTotal = messages.length
  store.transcriptHasOlder = false
  store.transcriptNextBefore = null
  store.transcriptLastMessageId = messages.at(-1)?.id || ''
  if (store.state?.session) {
    store.state.session.message_count = messages.length
    store.state.session.last_message_id = store.transcriptLastMessageId
  }
  syncChat()
}

export function applyTranscriptPage(page, prepend = false) {
  if (!page || !Array.isArray(page.messages)) return
  if (prepend) {
    if (page.offset + page.messages.length !== store.transcriptOffset) return
    store.transcriptMessages = [...page.messages, ...store.transcriptMessages]
    store.transcriptOffset = page.offset
  } else {
    store.transcriptMessages = page.messages
    store.transcriptOffset = page.offset || 0
  }
  store.transcriptTotal = page.total || 0
  store.transcriptHasOlder = !!page.has_older
  store.transcriptNextBefore = page.next_before ?? null
  if (!prepend) {
    store.transcriptLastMessageId = page.last_message_id || store.transcriptMessages.at(-1)?.id || ''
  } else if (store.transcriptLastMessageId && store.transcriptMessages.at(-1)?.id) {
    store.transcriptLastMessageId = store.transcriptMessages.at(-1).id
  }
  if (store.state?.session) {
    store.state.session.message_count = store.transcriptTotal
    store.state.session.last_message_id = store.transcriptLastMessageId
  }
  store.ledger = store.state?.session?.ledger || store.ledger
  syncChat()
}

export function inlineTranscript(session) {
  if (!session) return null
  const list = session.mode === 'conclave' ? session.conclave_messages : session.messages
  return Array.isArray(list) ? list : null
}

export function applyPayload(payload, resetChat = true) {
  if (!payload?.workspace || payload.workspace.id !== store.workspace?.id) return
  const previous = store.state?.session
  const next = payload.state?.session
  const previousKey = previous ? `${previous.id}:${previous.mode}` : ''
  const nextKey = next ? `${next.id}:${next.mode}` : ''
  const sessionChanged = nextKey !== runtime.transcriptKey && (!!runtime.transcriptKey || previousKey !== nextKey)
  runtime.stateVersion++
  if (sessionChanged) {
    resetTranscriptState()
    store.lastError = ''
    store.pendingQuestion = null
    resetChat = true
    runtime.transcriptKey = nextKey
  } else if (!runtime.transcriptKey && nextKey) {
    runtime.transcriptKey = nextKey
  }
  if (!payload.state?.busy && next?.mode === 'build' &&
      previous?.last_message_id !== next?.last_message_id) resetChat = true
  store.workspace = payload.workspace
  store.state = payload.state
  store.models = payload.models || []
  store.providers = payload.providers || []
  store.sessions = payload.sessions || []
  store.profile = payload.profile || null
  store.profileName = payload.profile_name || payload.state?.profile_name || ''
  store.profiles = payload.profiles || []
  store.counters = payload.counters || store.counters
  if (sessionChanged || store.conclave?.run?.id !== payload.conclave?.run?.id) {
    store.pendingTeamAction = null
  }
  store.conclave = payload.conclave || null
  store.reconcile = payload.reconcile || null
  store.pendingQuestion = payload.pending_question || null
  store.ledger = payload.state?.session?.ledger || store.ledger
  store.resources = payload.resources || store.resources
  if (payload.server?.generation) store.serverGeneration = payload.server.generation
  const inline = inlineTranscript(next)
  if (inline) {
    setInlineTranscript(inline)
  } else if (sessionChanged) {
    syncChat()
  }
  store.busy = !!payload.state?.busy
  if (store.busy) armWatchdog()
  else {
    clearWatchdog()
    store.phase = ''
    store.requestStartedAt = 0
  }
  if (store.busy && !store.requestStartedAt) store.requestStartedAt = Date.now()
}
