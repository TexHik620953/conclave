import { test } from 'node:test'
import assert from 'node:assert/strict'
import { api } from '../src/api.js'
import { answerQuestion, applyPayload, chatDrafts, closeWorkspace, handleEvent, loadOlderTranscript, newSession, openSession, refreshBoard, refreshState, refreshTranscript, regenerate, revertTo, sendMessage, sendToTeam, store } from '../src/store.js'

test('API commands carry one-time operation ids and session versions', async () => {
  const seen = []
  const originalFetch = globalThis.fetch
  globalThis.fetch = async (url, options = {}) => {
    seen.push({ url, body: options.body ? JSON.parse(options.body) : null })
    return new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } })
  }
  try {
    await api.setMode('ws_1', 'build')
    await api.send('ws_1', 'hello', { id: 'ses_1', mode: 'build', session_version: 'v1' })
    await api.deleteTask('ws_1', 'T-1')
  } finally {
    globalThis.fetch = originalFetch
  }
  assert.ok(seen[0].body.operation_id)
  assert.equal(seen[1].body.session_version, 'v1')
  assert.ok(seen[1].body.operation_id)
  assert.notEqual(seen[0].body.operation_id, seen[1].body.operation_id)
  assert.match(seen[2].url, /operation_id=/)
})
import { transcripts, titleOf } from '../src/conversations.js'

const workspace = { id: 'ws_1' }
test('a rejected retry restores the previous response even when refresh fails', async t => {
  store.workspace = workspace
  const saved = payload('build')
  saved.state.session.messages.push({role: 'assistant', content: 'original', id: 'm2'})
  applyPayload(saved)
  t.mock.method(api, 'regenerate', async () => { throw Error('rejected') })
  t.mock.method(api, 'state', async () => { throw Error('offline') })
  await regenerate(1)
  assert.equal(store.busy, false)
  assert.equal(store.lastError, 'rejected')
  assert.equal(store.chat.at(-1).content, 'original')
  closeWorkspace()
})

test('an earlier state refresh cannot unlock a pending send', async t => {
  store.workspace = workspace
  applyPayload(payload('build'))
  t.mock.method(api, 'state', async () => payload('build'))
  t.mock.method(api, 'send', async () => {})
  const refresh = refreshState(true)
  await sendMessage('in flight')
  await refresh
  assert.equal(store.busy, true)
  assert.equal(store.chat.at(-1).content, 'in flight')
  closeWorkspace()
})

test('an idle refresh picks up a newer answer in the same session', () => {
  store.workspace = workspace
  applyPayload(payload('build'))
  const saved = payload('build')
  saved.state.session.messages.push({role:'assistant', content:'recovered', id:'m2'})
  applyPayload(saved, false)
  assert.equal(store.chat.at(-1).content, 'recovered')
  closeWorkspace()
})
test('legacy history exposes both transcripts and uses type-specific draft titles', () => {
  const rows = transcripts({ id: 's1', mode: 'build', has_chat: true, has_team: true })
  assert.deepEqual(rows.map(titleOf), ['Untitled chat', 'Untitled team session'])
  assert.deepEqual(rows.map(s => s.id), ['s1', 's1'])
})

test('Send to Team stages an editable draft with a link back and no model call', async t => {
  store.workspace = workspace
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
  chatDrafts.delete(key)
  closeWorkspace()
})
function payload(mode) {
  return { workspace, state: { session: {
    id: 'ses_1', mode,
    messages: [{ role: 'user', content: 'build' }],
    conclave_messages: [{ role: 'user', content: 'team' }],
  } } }
}

test('changing modes replaces the transcript even on a partial update', () => {
  store.workspace = workspace
  applyPayload(payload('build'))
  assert.equal(store.chat[0].content, 'build')
  applyPayload(payload('conclave'), false)
  assert.equal(store.chat[0].content, 'team')
  closeWorkspace()
})

test('late responses cannot reopen a closed workspace or replace its board', async t => {
  store.workspace = workspace
  t.mock.method(api, 'state', async () => payload('build'))
  t.mock.method(api, 'board', async () => ({ tasks: [{ id: 'old' }] }))
  const pending = [refreshBoard(), refreshState(true)]
  closeWorkspace()
  await Promise.all(pending)
  assert.equal(store.workspace, null)
  assert.deepEqual(store.board.tasks, [])
})

test('revert removes the prompt, returns its text and does not regenerate', async t => {
  store.workspace = workspace
  applyPayload(payload('build'))
  let reverted = null
  let regenerated = false
  t.mock.method(api, 'revert', async (id, index) => { reverted = { id, index }; return payload('build') })
  t.mock.method(api, 'regenerate', async () => { regenerated = true })
  const key = 'ws_1:ses_1:build'
  chatDrafts.delete(key)
  assert.equal(await revertTo(0, 'prompt text'), true)
  assert.deepEqual(reverted, { id: 'ws_1', index: 0 })
  assert.equal(regenerated, false)
  assert.equal(chatDrafts.get(key), 'prompt text')
  chatDrafts.delete(key)
  closeWorkspace()
})

test('new chat on an empty draft is a client-side no-op', async t => {
  store.workspace = workspace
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
    closeWorkspace()
  }
  assert.equal(called, false)
  assert.equal(focused, 1)
  assert.equal(store.state, null)
})

test('inline question answers are sent and cleared from server state', async t => {
  store.workspace = workspace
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
  closeWorkspace()
})

function transcriptState() {
  return {
    workspace,
    state: { session: { id: 'ses_1', mode: 'build', message_count: 4, last_message_id: 'm3' } },
  }
}

test('transcript pages use stable global indices and preserve earlier messages', async t => {
  store.workspace = workspace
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
  closeWorkspace()
})

test('50 events in 100ms coalesce to at most one background read and one pending read', async t => {
  store.workspace = workspace
  store.view = 'board'
  applyPayload({ workspace, state: { session: { id: 'ses_1', mode: 'build', message_count: 0 } } }, true)
  const calls = { state: 0, board: 0 }
  t.mock.method(api, 'state', async () => {
    calls.state++
    await new Promise(resolve => setTimeout(resolve, 30))
    return { workspace, state: { session: { id: 'ses_1', mode: 'build', message_count: 0 } } }
  })
  t.mock.method(api, 'board', async () => {
    calls.board++
    await new Promise(resolve => setTimeout(resolve, 30))
    return { tasks: [] }
  })
  for (let i = 0; i < 50; i++) handleEvent({ type: 'board.changed', seq: i + 1, text: 'task updated' })
  await new Promise(resolve => setTimeout(resolve, 240))
  assert.equal(calls.state, 1)
  assert.equal(calls.board, 1)
  // A trigger during the in-flight read schedules exactly one deferred read.
  let releaseState
  let releaseBoard
  const baseState = api.state
  const baseBoard = api.board
  t.mock.method(api, 'state', async () => {
    calls.state++
    if (calls.state === 2) await new Promise(resolve => { releaseState = resolve })
    return { workspace, state: { session: { id: 'ses_1', mode: 'build', message_count: 0 } } }
  })
  t.mock.method(api, 'board', async () => {
    calls.board++
    if (calls.board === 2) await new Promise(resolve => { releaseBoard = resolve })
    return { tasks: [] }
  })
  handleEvent({ type: 'queue.changed', seq: 51 })
  await new Promise(resolve => setTimeout(resolve, 170))
  handleEvent({ type: 'queue.changed', seq: 52 })
  handleEvent({ type: 'queue.changed', seq: 53 })
  await new Promise(resolve => setTimeout(resolve, 40))
  assert.equal(calls.state, 2)
  assert.equal(calls.board, 2)
  releaseState()
  releaseBoard()
  await new Promise(resolve => setTimeout(resolve, 80))
  assert.equal(calls.state, 3)
  assert.equal(calls.board, 3)
  void baseState
  void baseBoard
  closeWorkspace()
})

test('a background read failure marks the resource stale and retry clears it', async t => {
  store.workspace = workspace
  store.view = 'board'
  applyPayload({ workspace, state: { session: { id: 'ses_1', mode: 'build', message_count: 0 } } }, true)
  t.mock.method(api, 'board', async () => { throw Error('offline') })
  await refreshBoard()
  assert.equal(store.stale.board, true)
  t.mock.method(api, 'board', async () => ({ tasks: [] }))
  await refreshBoard()
  assert.equal(store.stale.board, false)
  closeWorkspace()
})

test('an event sequence gap resyncs the workspace resources', async t => {
  store.workspace = workspace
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
  await new Promise(resolve => setTimeout(resolve, 80))
  assert.equal(stateCalls, 1)
  assert.equal(transcriptCalls, 1)
  assert.ok(store.resyncRevision >= 1)
  closeWorkspace()
})
