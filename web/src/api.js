function newOperationId() {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID()
  return 'op_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2)
}

async function request(path, options = {}) {
  if ((options.method || 'GET') !== 'GET' && typeof options.body === 'string' && options.body.trim()) {
    try {
      const body = JSON.parse(options.body)
      if (body && typeof body === 'object' && !Array.isArray(body) && !body.operation_id) {
        body.operation_id = newOperationId()
        options = { ...options, body: JSON.stringify(body) }
      }
    } catch {}
  }
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    ...options,
  })
  const text = await res.text()
  let data = null
  try { data = text ? JSON.parse(text) : null } catch { data = text }
  if (!res.ok) {
    const msg = data && data.error ? data.error : (text || res.statusText)
    const error = new Error(msg)
    error.status = res.status
    throw error
  }
  if (data && Array.isArray(data.warnings) && data.warnings.length) {
    window.dispatchEvent(new CustomEvent('conclave-config-warning', { detail: data.warnings }))
  }
  return data
}

function chatAction(path, id, session, fields = {}) {
  const last = session?.mode === 'build' && path !== 'cancel'
    ? (session.last_message_id || session.messages?.at(-1)?.id || '')
    : undefined
  return request('/api/' + path, {
    method: 'POST',
    body: JSON.stringify({
      id, session_id: session?.id, mode: session?.mode, expected_plan: session?.plan_only,
      last_message_id: last,
      session_version: path === 'cancel' ? undefined : session?.session_version,
      ...fields,
    }),
  })
}

export const api = {
  health: () => request('/api/health'),
  logs: () => request('/api/logs'),
  questions: (id, status = '', opts = {}) => request('/api/questions?id=' + encodeURIComponent(id) + '&status=' + encodeURIComponent(status), opts),
  deleteQuestion: (id, setId) => request('/api/questions?id=' + encodeURIComponent(id) + '&set_id=' + encodeURIComponent(setId) + '&operation_id=' + encodeURIComponent(newOperationId()), { method: 'DELETE' }),
  answerQuestions: (id, setId, answers) => request('/api/questions/answer', { method: 'POST', body: JSON.stringify({ id, set_id: setId, answers }) }),
  usage: (id, group = 'models', opts = {}) => request('/api/usage?id=' + encodeURIComponent(id) + '&group=' + group, opts),
  agents: (id, opts = {}) => request('/api/agents?id=' + encodeURIComponent(id), opts),
  config: (workspaceId) => request('/api/config' + (workspaceId ? '?id=' + encodeURIComponent(workspaceId) : '')),
  saveProvider: (payload) => request('/api/config/providers', { method: 'POST', body: JSON.stringify(payload) }),
  deleteProvider: (name) => request('/api/config/providers?name=' + encodeURIComponent(name), { method: 'DELETE' }),
  setKey: (provider, apiKey) => request('/api/config/key', { method: 'POST', body: JSON.stringify({ provider, api_key: apiKey }) }),
  saveModel: (payload) => request('/api/config/model', { method: 'POST', body: JSON.stringify(payload) }),
  saveProfile: (name, profile, workspaceId = '') => request('/api/config/profile', { method: 'POST', body: JSON.stringify({ name, profile, workspace_id: workspaceId }) }),
  setDefaultProfile: (profile) => request('/api/config/default-profile', { method: 'POST', body: JSON.stringify({ profile }) }),
  deleteProfile: (name, workspaceId = '') => request('/api/config/profile?name=' + encodeURIComponent(name) + (workspaceId ? '&id=' + encodeURIComponent(workspaceId) : ''), { method: 'DELETE' }),
  saveMCP: (payload) => request('/api/config/mcp', { method: 'POST', body: JSON.stringify(payload) }),
  deleteMCP: (name) => request('/api/config/mcp?name=' + encodeURIComponent(name), { method: 'DELETE' }),
  saveSearch: (payload) => request('/api/config/search', { method: 'POST', body: JSON.stringify(payload) }),
  clearSearchKey: () => request('/api/config/search', { method: 'DELETE' }),
  saveServer: (payload) => request('/api/config/server', { method: 'POST', body: JSON.stringify(payload) }),
  deleteModel: (provider, model) => request('/api/config/model?provider=' + encodeURIComponent(provider) + '&model=' + encodeURIComponent(model), { method: 'DELETE' }),
  testProvider: (provider) => request('/api/config/test', { method: 'POST', body: JSON.stringify({ provider }) }),
  openaiLogin: () => request('/api/config/openai/login', { method: 'POST' }),
  openaiLoginStatus: () => request('/api/config/openai/status'),
  openaiLogout: () => request('/api/config/openai/logout', { method: 'POST' }),
  fs: (path = '') => request('/api/fs?path=' + encodeURIComponent(path)),
  workspaces: () => request('/api/workspaces'),
  clearWorkspace: (id, mode) => request('/api/workspace?id=' + encodeURIComponent(id) + '&mode=' + mode, { method: 'DELETE' }),
  openWorkspace: (path, create = false) => request('/api/workspace/open', {
    method: 'POST', body: JSON.stringify({ path, create, new_only: create }),
  }),
  /** @returns {Promise<import('./dto.js').WorkspacePayload>} */
  state: (id, opts = {}) => request('/api/state?id=' + encodeURIComponent(id), opts),
  /** @returns {Promise<import('./dto.js').TranscriptPage>} */
  transcript: (id, sessionId, mode, before = '', opts = {}) => request(
    '/api/transcript?id=' + encodeURIComponent(id) +
    '&session_id=' + encodeURIComponent(sessionId || '') +
    '&mode=' + encodeURIComponent(mode || '') +
    '&limit=80' +
    (before === '' || before == null ? '' : '&before=' + encodeURIComponent(before)),
    opts,
  ),
  send: (id, text, session) => chatAction('message', id, session, { text }),
  cancel: (id, session) => chatAction('cancel', id, session),
  revert: (id, index, session) => chatAction('chat/revert', id, session, { index }),
  fork: (id, index, session) => chatAction('chat/fork', id, session, { index }),
  regenerate: (id, index, session) => chatAction('chat/regenerate', id, session, { index }),
  continueChat: (id, session) => chatAction('chat/continue', id, session),
  setMode: (id, mode) => request('/api/mode', { method: 'POST', body: JSON.stringify({ id, mode }) }),
  setModel: (id, model, session) => chatAction('model', id, session, { model }),
  setProfile: (id, profile) => request('/api/profile', { method: 'POST', body: JSON.stringify({ id, profile }) }),
  setModelRef: (id, provider, value) => request('/api/model', { method: 'POST', body: JSON.stringify({ id, provider, value }) }),
  setEffort: (id, effort, session) => chatAction('effort', id, session, { effort }),
  setPlanOnly: (id, value, session) => chatAction('plan-only', id, session, { plan_only: value }),
  newSession: (id, mode, session_id) => request('/api/session/new', { method: 'POST', body: JSON.stringify({ id, mode, session_id }) }),
  openSession: (id, sessionId, mode) => request('/api/sessions/open', { method: 'POST', body: JSON.stringify({ id, session_id: sessionId, mode }) }),
  deleteSession: (id, sessionId) => request('/api/session/delete', { method: 'POST', body: JSON.stringify({ id, session_id: sessionId }) }),
  renameSession: (id, sessionId, title) => request('/api/session/rename', { method: 'POST', body: JSON.stringify({ id, session_id: sessionId, title }) }),
  compact: (id, session) => chatAction('compact', id, session),
  providers: (id) => request('/api/providers?id=' + encodeURIComponent(id)),
  addProvider: (id, payload) => request('/api/providers', { method: 'POST', body: JSON.stringify({ id, ...payload }) }),
  providerModels: (id, provider) => request('/api/providers/models', { method: 'POST', body: JSON.stringify({ id, provider }) }),
  addModel: (id, provider, value) => request('/api/providers/model', { method: 'POST', body: JSON.stringify({ id, provider, value }) }),
  bindProject: (id, projectId, create = false) => request('/api/project/bind', { method: 'POST', body: JSON.stringify({ id, project_id: projectId, new_project: create }) }),
  /** @returns {Promise<import('./dto.js').BoardResponse>} */
  board: (id, opts = {}) => request('/api/board?id=' + encodeURIComponent(id), opts),
  createTask: (id, task) => request('/api/board/task', { method: 'POST', body: JSON.stringify({ id, task }) }),
  updateTask: (id, taskId, task, revision = 0) => request('/api/board/task', { method: 'POST', body: JSON.stringify({ id, task_id: taskId, revision, task }) }),
  deleteTask: (id, taskId) => request('/api/board/task?id=' + encodeURIComponent(id) + '&task=' + encodeURIComponent(taskId) + '&operation_id=' + encodeURIComponent(newOperationId()), { method: 'DELETE' }),
  transition: (id, taskId, status, revision) => request('/api/board/transition', { method: 'POST', body: JSON.stringify({ id, task_id: taskId, status, revision }) }),
  comment: (id, taskId, body) => request('/api/board/comment', { method: 'POST', body: JSON.stringify({ id, task_id: taskId, body }) }),
  taskDetail: (id, taskId, opts = {}) => request('/api/board/task/detail?id=' + encodeURIComponent(id) + '&task=' + encodeURIComponent(taskId), opts),
  taskLogs: (id, taskId, attemptId, opts = {}) => request('/api/board/task/logs?id=' + encodeURIComponent(id) + '&task=' + encodeURIComponent(taskId) + '&attempt=' + encodeURIComponent(attemptId), opts),
  queue: (id, action) => request('/api/board/queue', { method: 'POST', body: JSON.stringify({ id, action }) }),
  conclave: (id, action, run_id) => request('/api/conclave/action', { method: 'POST', body: JSON.stringify({ id, action, run_id }) }),
  conclavePreview: (id, runId) => request('/api/conclave/preview?id=' + encodeURIComponent(id) + (runId ? '&run_id=' + encodeURIComponent(runId) : '')),
  conclaveApply: (id, payload) => request('/api/conclave/apply', { method: 'POST', body: JSON.stringify({ id, ...payload }) }),
}

function subscribe(path, handlers, onStatus) {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  const url = `${proto}://${location.host}${path}`
  let closed = false
  let ws
  let retry
  const connect = () => {
    if (closed) return
    ws = new WebSocket(url)
    ws.onopen = () => { if (!closed) onStatus?.(true) }
    ws.onmessage = e => {
      if (closed) return
      try { handlers(JSON.parse(e.data)) } catch (err) { console.error(err) }
    }
    ws.onclose = () => {
      if (closed) return
      onStatus?.(false)
      retry = setTimeout(connect, 1200)
    }
    ws.onerror = () => { try { ws.close() } catch {} }
  }
  connect()
  return () => { closed = true; clearTimeout(retry); ws.close() }
}

export function connectGlobalEvents(handlers) {
  return subscribe('/ws/global', handlers)
}

export function connectEvents(id, handlers, onStatus) {
  return subscribe(`/ws?id=${encodeURIComponent(id)}`, handlers, onStatus)
}
