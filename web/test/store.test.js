import { afterEach, beforeEach, test } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import assert from 'node:assert/strict'
import { api } from '../src/api.js'
import { useGlobalEvents } from '../src/composables/useGlobalEvents.js'
import { answerQuestion, applyPayload, chatDrafts, closeWorkspace, conclaveAction, handleEvent, loadOlderTranscript, newSession, openSession, refreshBoard, refreshState, refreshTranscript, regenerate, revertTo, sendMessage, sendToTeam, store } from '../src/store.js'

const workspace = { id: 'ws_1' }
beforeEach(t => {
  // Keep the notification and refresh timers local to each test.
  t.mock.timers.enable({ apis: ['setTimeout'] })
  store.workspace = workspace
})
afterEach(() => {
  closeWorkspace()
  store.toasts = []
  store.notifications = []
  chatDrafts.clear()
})

test('API commands carry one-time operation ids and session versions', async t => {
  const seen = []
  t.mock.method(globalThis, 'fetch', async (url, options = {}) => {
    seen.push({ url, body: options.body ? JSON.parse(options.body) : null })
    return Response.json({ ok: true })
  })
  const session = { id: 'ses_1', mode: 'build', session_version: 'v1' }
  await api.setModel(workspace.id, 'fake/model', session)
  await api.send(workspace.id, 'hello', session)
  await api.deleteTask(workspace.id, 'T-1')
  assert.ok(seen[0].body.operation_id)
  assert.equal(seen[0].body.session_version, 'v1')
  assert.equal(seen[0].body.model, 'fake/model')
  assert.ok(seen[1].body.operation_id)
  assert.notEqual(seen[0].body.operation_id, seen[1].body.operation_id)
  assert.match(seen[2].url, /operation_id=/)
})

test('other workspaces refresh counts without a notification for every board change', () => {
  let reloads = 0
  const { handleGlobalEvent } = useGlobalEvents({
    globalConfigOpen: { value: false },
    isNavigating: () => false,
    scheduleRecentReload: () => { reloads++ },
  })
  handleGlobalEvent({ workspace_id: 'ws_2', type: 'board.changed' })
  assert.equal(reloads, 1)
  assert.equal(store.toasts.length, 0)
  handleGlobalEvent({ workspace_id: 'ws_2', type: 'task.finished', text: 'Task accepted' })
  assert.deepEqual(store.toasts.map(t => t.message), ['Task accepted'])
  const event = { workspace_id: 'ws_2', type: 'task.finished', task_id: 'T-1', payload: { outcome: 'failed', status: 'blocked' } }
  handleGlobalEvent(event)
  handleGlobalEvent(event)
  assert.equal(store.toasts[0].count, 2)
  assert.equal(store.toasts[0].kind, 'error')
  for (let i = 0; i < 32; i++) handleGlobalEvent({ ...event, task_id: `T-${i + 2}` })
  assert.equal(store.toasts.length, 3)
  assert.equal(store.notifications.length, 30)
})

test('Team and Board share an action lock and ignore replies for another run', async t => {
  const team = id => ({ ...payload('conclave'), conclave: { run: { id } } })
  applyPayload(team('first'))
  const replies = []
  t.mock.method(api, 'conclave', (id, action, run) => new Promise(resolve => {
    replies.push(() => resolve(team(run)))
  }))
  const first = conclaveAction('approve')
  const duplicate = conclaveAction('approve')
  assert.equal(replies.length, 1)
  assert.equal(await duplicate, false)
  applyPayload(team('next'))
  const next = conclaveAction('resume')
  assert.equal(replies.length, 2)
  replies[0]()
  assert.equal(await first, false)
  assert.equal(store.conclave.run.id, 'next')
  assert.equal(await conclaveAction('cancel'), false)
  replies[1]()
  assert.equal(await next, true)
  assert.ok(!store.pendingTeamAction)
})

test('closing a workspace invalidates a delayed Team command even after reopening it', async t => {
  const team = { ...payload('conclave'), conclave: { run: { id: 'run' } } }
  applyPayload(team)
  let release
  t.mock.method(api, 'conclave', () => new Promise(resolve => { release = resolve }))
  const request = conclaveAction('pause')
  closeWorkspace()
  store.workspace = workspace
  applyPayload(team)
  release({ ...team, state: { ...team.state, busy: true } })
  assert.equal(await request, false)
  assert.equal(store.busy, false)
  assert.ok(!store.pendingTeamAction)
})

test('a rejected retry restores the previous response even when refresh fails', async t => {
  const saved = payload('build')
  saved.state.session.messages.push({role: 'assistant', content: 'original', id: 'm2'})
  applyPayload(saved)
  t.mock.method(api, 'regenerate', async () => { throw Error('rejected') })
  t.mock.method(api, 'state', async () => { throw Error('offline') })
  await regenerate(1)
  assert.equal(store.busy, false)
  assert.equal(store.lastError, 'rejected')
  assert.equal(store.chat.at(-1).content, 'original')
})

test('an earlier state refresh cannot unlock a pending send', async t => {
  applyPayload(payload('build'))
  t.mock.method(api, 'state', async () => payload('build'))
  t.mock.method(api, 'send', async () => {})
  const refresh = refreshState(true)
  await sendMessage('in flight')
  await refresh
  assert.equal(store.busy, true)
  assert.equal(store.chat.at(-1).content, 'in flight')
})

test('an idle refresh picks up a newer answer in the same session', () => {
  applyPayload(payload('build'))
  const saved = payload('build')
  saved.state.session.messages.push({role:'assistant', content:'recovered', id:'m2'})
  applyPayload(saved, false)
  assert.equal(store.chat.at(-1).content, 'recovered')
})
test('Send to Team stages an editable draft with a link back and no model call', async t => {
  applyPayload(payload('build'))
  const key = 'ws_1:ses_team:conclave'
  t.mock.method(api, 'newSession', async (id, mode, source) => {
    assert.equal(mode, 'conclave')
    assert.equal(source, 'ses_1')
    return { workspace, state: { session: { id: 'ses_team', mode, source_session_id: source } } }
  })
  const send = t.mock.method(api, 'send', async () => {})
  t.mock.method(api, 'openSession', async (id, session, mode) => {
    assert.equal(session, 'ses_1')
    assert.equal(mode, 'build')
    return payload('build')
  })
  await sendToTeam('Review this plan')
  assert.equal(store.chat.length, 0)
  assert.equal(chatDrafts.get(key), 'Review this plan')
  assert.equal(send.mock.callCount(), 0)
  assert.equal(await openSession(store.state.session.source_session_id, 'build'), true)
  assert.equal(store.chat[0].content, 'build')
})
function payload(mode) {
  return { workspace, state: { session: {
    id: 'ses_1', mode,
    messages: [{ role: 'user', content: 'build' }],
    conclave_messages: [{ role: 'user', content: 'team' }],
  } } }
}

test('changing modes replaces the transcript even on a partial update', () => {
  applyPayload(payload('build'))
  assert.equal(store.chat[0].content, 'build')
  applyPayload(payload('conclave'), false)
  assert.equal(store.chat[0].content, 'team')
})

test('late responses cannot reopen a closed workspace or replace its board', async t => {
  t.mock.method(api, 'state', async () => payload('build'))
  t.mock.method(api, 'board', async () => ({ tasks: [{ id: 'old' }] }))
  const pending = [refreshBoard(), refreshState(true)]
  closeWorkspace()
  await Promise.all(pending)
  assert.equal(store.workspace, null)
  assert.deepEqual(store.board.tasks, [])
})

test('revert removes the prompt, returns its text and does not regenerate', async t => {
  applyPayload(payload('build'))
  let reverted = null
  let regenerated = false
  t.mock.method(api, 'revert', async (id, index) => { reverted = { id, index }; return payload('build') })
  t.mock.method(api, 'regenerate', async () => { regenerated = true })
  const key = 'ws_1:ses_1:build'
  assert.equal(await revertTo(0, 'prompt text'), true)
  assert.deepEqual(reverted, { id: 'ws_1', index: 0 })
  assert.equal(regenerated, false)
  assert.equal(chatDrafts.get(key), 'prompt text')
})

test('new chat on an empty draft is a client-side no-op', async t => {
  const draft = payload('build')
  draft.state.session = { id: 'ses_draft', mode: 'build', title: 'New session', messages: [], conclave_messages: [] }
  draft.sessions = []
  applyPayload(draft, true)
  let called = false
  let focused = 0
  t.mock.method(api, 'newSession', async () => { called = true; return draft })
  globalThis.window = { dispatchEvent: event => { if (event.type === 'conclave-focus-composer') focused++ } }
  try {
    await newSession()
  } finally {
    delete globalThis.window
  }
  assert.equal(called, false)
  assert.equal(focused, 1)
  assert.equal(store.state.session.id, 'ses_draft')
})

test('inline question answers are sent and cleared from server state', async t => {
  const withQuestion = payload('build')
  withQuestion.pending_question = { id: 'q1', title: 'Fruit?', questions: [{ id: 'q1', text: 'Fruit?', type: 'single' }] }
  applyPayload(withQuestion, true)
  assert.equal(store.pendingQuestion.id, 'q1')
  let sent = null
  t.mock.method(api, 'answerQuestions', async (id, setId, answers) => { sent = { id, setId, answers }; return {} })
  t.mock.method(api, 'state', async () => ({ workspace, state: { session: { id: 'ses_1', mode: 'build' } }, pending_question: null }))
  const answers = { q1: { id: 'q1', selected: ['a'], custom_text: '' } }
  assert.equal(await answerQuestion('q1', answers), true)
  assert.deepEqual(sent, { id: 'ws_1', setId: 'q1', answers })
  assert.equal(store.pendingQuestion, null)
})

function transcriptState() {
  return {
    workspace,
    state: { session: { id: 'ses_1', mode: 'build', message_count: 4, last_message_id: 'm3' } },
  }
}

test('transcript pages use stable global indices and preserve earlier messages', async t => {
  applyPayload(transcriptState(), true)
  const pages = {
    '': {
      session_id: 'ses_1', mode: 'build', offset: 2, total: 4, has_older: true, next_before: 2, last_message_id: 'm3',
      messages: [{ id: 'm2', role: 'user', content: 'two' }, { id: 'm3', role: 'assistant', content: 'three' }],
    },
    2: {
      session_id: 'ses_1', mode: 'build', offset: 0, total: 4, has_older: false, last_message_id: 'm3',
      messages: [{ id: 'm0', role: 'user', content: 'zero' }, { id: 'm1', role: 'assistant', content: 'one' }],
    },
  }
  t.mock.method(api, 'transcript', async (id, sessionId, mode, before) => pages[before])
  await refreshTranscript(true)
  assert.equal(store.transcriptOffset, 2)
  assert.equal(store.transcriptHasOlder, true)
  assert.deepEqual(store.chat.map(m => m.content), ['two', 'three'])
  assert.deepEqual(store.chat.map(m => m.messageIndex), [2, 3])
  assert.equal(await loadOlderTranscript(), true)
  assert.equal(store.transcriptOffset, 0)
  assert.equal(store.transcriptHasOlder, false)
  assert.deepEqual(store.chat.map(m => m.content), ['zero', 'one', 'two', 'three'])
  assert.deepEqual(store.chat.map(m => m.messageIndex), [0, 1, 2, 3])
})

test('Board changes coalesce into one read and one follow-up during a slow request', async t => {
  store.view = 'board'
  applyPayload(payload('build'))
  let release
  const gate = new Promise(resolve => { release = resolve })
  const state = t.mock.method(api, 'state', async () => { await gate; return payload('build') })
  const board = t.mock.method(api, 'board', async () => { await gate; return { tasks: [] } })
  const calls = () => [state.mock.callCount(), board.mock.callCount()]
  for (let i = 0; i < 50; i++) handleEvent({ type: 'board.changed', seq: i + 1, text: 'task updated' })
  assert.equal(store.toasts.length, 0)
  t.mock.timers.tick(150)
  await setImmediate()
  assert.deepEqual(calls(), [1, 1])
  handleEvent({ type: 'queue.changed', seq: 51 })
  handleEvent({ type: 'queue.changed', seq: 52 })
  t.mock.timers.tick(150)
  await setImmediate()
  assert.deepEqual(calls(), [1, 1])
  release()
  await setImmediate()
  assert.deepEqual(calls(), [2, 2])
})

test('a background read failure marks the resource stale and retry clears it', async t => {
  store.view = 'board'
  applyPayload({ workspace, state: { session: { id: 'ses_1', mode: 'build', message_count: 0 } } }, true)
  t.mock.method(api, 'board', async () => { throw Error('offline') })
  await refreshBoard()
  assert.equal(store.stale.board, true)
  t.mock.method(api, 'board', async () => ({ tasks: [] }))
  await refreshBoard()
  assert.equal(store.stale.board, false)
})

test('an event sequence gap resyncs the workspace resources', async t => {
  store.view = 'chat'
  applyPayload(transcriptState(), true)
  let stateCalls = 0
  let transcriptCalls = 0
  t.mock.method(api, 'state', async () => {
    stateCalls++
    return transcriptState()
  })
  t.mock.method(api, 'transcript', async () => {
    transcriptCalls++
    return { session_id: 'ses_1', mode: 'build', offset: 0, total: 0, has_older: false, messages: [] }
  })
  handleEvent({ type: 'noop', seq: 1 })
  handleEvent({ type: 'noop', seq: 4 })
  await setImmediate()
  assert.equal(stateCalls, 1)
  assert.equal(transcriptCalls, 1)
  assert.ok(store.resyncRevision >= 1)
})
