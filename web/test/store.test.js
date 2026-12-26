import { test } from 'node:test'
import assert from 'node:assert/strict'
import { api } from '../src/api.js'
import { applyPayload, closeWorkspace, refreshBoard, refreshState, store } from '../src/store.js'

const workspace = { id: 'ws_1' }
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
