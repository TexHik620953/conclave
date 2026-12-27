import test from 'node:test'
import assert from 'node:assert/strict'
import { formatCommand, optionalInt, parsePairs, profilePayload, splitCommand, validDuration, workerCapacity } from '../src/configForm.js'
import { workerAccess, workflowProfile, workflows } from '../src/workflows.js'

test('workflows keep model routing and grant edits only to development roles', () => {
  const base = { agent: { model: 'p/chat' }, workers: [{ id: 'coder', model: 'p/code', retry_model: 'p/retry' }] }
  for (const template of workflows) {
    const { workers } = workflowProfile(base, template)
    const editors = workers.filter(w => workerAccess(w, {}) === 'Edit')
    assert.deepEqual(editors.map(w => w.id), ['Development', 'Full cycle'].includes(template.name) ? ['coder', 'senior'] : [])
    for (const w of workers) {
      assert.equal(workerAccess(w, { write: 'deny', shell: 'deny' }), 'Inspect')
      assert.equal(w.model, w.id === 'coder' ? 'p/code' : 'p/chat')
      if (w.id === 'coder') assert.equal(w.retry_model, 'p/retry')
    }
  }
})

test('parsePairs reads KEY=VALUE lines and ignores blanks/comments', () => {
  assert.deepEqual(parsePairs('A=1\n\n# note\nB = two=2', 'Headers'), { A: '1', B: 'two=2' })
  assert.throws(() => parsePairs('broken', 'Headers'), /Headers line 1: use KEY=VALUE/)
  assert.throws(() => parsePairs('=x', 'Environment'), /Environment line 1/)
})

test('splitCommand honours quotes and rejects unclosed quotes', () => {
  assert.deepEqual(splitCommand('npx -y "@playwright/mcp@latest" --flag'), ['npx', '-y', '@playwright/mcp@latest', '--flag'])
  assert.deepEqual(splitCommand("cmd 'a b' c\\ d"), ['cmd', 'a b', 'c d'])
  const command = ['C:\\Program Files\\MCP\\run.exe', '--path', "D:\\A user's project\\", '', '"hello"']
  assert.deepEqual(splitCommand(formatCommand(command)), command)
  assert.deepEqual(splitCommand('"C:\\Program Files\\MCP\\run.exe" D:\\data'), [command[0], 'D:\\data'])
  assert.throws(() => splitCommand('cmd "oops'), /unclosed quote/)
})

test('profilePayload normalizes workers, limits, steps and timeouts', () => {
  const out = profilePayload({
    agent: { model: 'p/m', max_steps: '12' },
    master: { model: '', max_steps: '' },
    timeouts: { first_token: ' 180s ', idle: '' },
    limits: { max_parallel: '4', max_iterations: '6' },
    workers: [{ id: 'coder', model: 'p/m', instances: '2', complexity: [1, 3], max_steps: '' }],
  })
  assert.equal(out.agent.max_steps, 12)
  assert.equal('max_steps' in out.master, false)
  assert.deepEqual(out.timeouts, { first_token: '180s', idle: '' })
  assert.deepEqual(out.limits, { max_parallel: 4, max_iterations: 6 })
  assert.deepEqual(out.workers, [{
    id: 'coder', model: 'p/m', instances: 2, effort: 'medium', complexity: [1, 3], retry_model: '', retry_effort: '',
  }])
  out.workers.push({ model: 'p/other', instances: 1 }, { model: 'q/other', instances: 1 })
  assert.deepEqual(workerCapacity(out, { p: { max_parallel: 1 } }), { total: 4, limit: 4, concurrent: 2, capped: ['p: 1'] })
})

test('validDuration and optionalInt accept only sane values', () => {
  assert.equal(validDuration('180s'), true)
  assert.equal(validDuration('1m30s'), true)
  assert.equal(validDuration('soon'), false)
  assert.equal(validDuration('0s'), false)
  assert.equal(optionalInt(''), undefined)
  assert.equal(optionalInt('12'), 12)
  assert.equal(optionalInt('abc'), 'abc')
})
