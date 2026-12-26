import { test } from 'node:test'
import assert from 'node:assert/strict'
import { api } from '../src/api.js'
import { answerQuestion, applyPayload, chatDrafts, closeWorkspace, newSession, openSession, refreshBoard, refreshState, regenerate, revertTo, sendMessage, sendToTeam, store } from '../src/store.js'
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
