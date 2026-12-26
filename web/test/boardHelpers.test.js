import test from 'node:test'
import assert from 'node:assert/strict'
import { detectLanguage, groupLogs, splitTool } from '../src/boardLogs.js'
import { attemptLabel, canDrop, primaryTarget, shortBranch, statusLabel, transitionLabel } from '../src/boardFormat.js'

test('groupLogs pairs tool_call with its tool_result or error and detects language', () => {
  const logs = groupLogs([
    { id: 1, kind: 'tool_call', content: 'shell go test ./...', created_at: '2026-01-01T00:00:00Z' },
    { id: 2, kind: 'tool_result', content: 'ok', level: 'info' },
    { id: 3, kind: 'tool_call', content: 'read_file {"path":"a.go"}', created_at: '2026-01-01T00:00:00Z' },
    { id: 4, kind: 'note', content: 'hello' },
  ])
  assert.equal(logs.length, 3)
  assert.equal(logs[0].type, 'tool')
  assert.equal(logs[0].name, 'shell')
  assert.equal(logs[0].args, 'go test ./...')
  assert.equal(logs[0].lang, 'bash')
  assert.equal(logs[0].result.id, 2)
  assert.equal(logs[1].lang, 'go')
  assert.equal(logs[1].result, null)
  assert.equal(logs[2].type, 'single')
  assert.deepEqual(splitTool('solo'), { name: 'solo', args: '' })
  assert.equal(detectLanguage('', '', 'diff --git a b'), 'diff')
  assert.equal(detectLanguage('', '', '  {"a":1}'), 'json')
  assert.equal(detectLanguage('', '', 'plain text'), '')
})

test('board transitions and labels follow allowed transitions', () => {
  const task = { status: 'review', allowed_transitions: ['done', 'ready', 'blocked'] }
  assert.equal(canDrop(task, 'done'), true)
  assert.equal(canDrop(task, 'in_progress'), false)
  assert.equal(canDrop(null, 'ready'), false)
  assert.equal(transitionLabel(task, 'done'), 'Approve result')
  assert.equal(transitionLabel(task, 'ready'), 'Reject result')
  assert.equal(transitionLabel({ status: 'done' }, 'ready'), 'Reopen')
  assert.equal(transitionLabel({ status: 'blocked' }, 'ready'), 'Retry')
  assert.equal(transitionLabel({ status: 'backlog' }, 'needs_planning'), 'Needs Planning')
  assert.equal(primaryTarget(task, 'done'), true)
  assert.equal(primaryTarget({ status: 'backlog' }, 'ready'), true)
  assert.equal(primaryTarget({ status: 'blocked' }, 'done'), false)
  assert.equal(statusLabel('needs_planning'), 'needs planning')
  assert.equal(shortBranch('conclave/run-1/tasks/T-1'), 'T-1')
  assert.equal(attemptLabel(0), 'No attempts yet')
  assert.equal(attemptLabel(1), '1 attempt')
  assert.equal(attemptLabel(3), '3 attempts')
})
