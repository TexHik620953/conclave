import test from 'node:test'
import assert from 'node:assert/strict'
import { askFailure, askQuestions, askSummary, buildTurns, parseToolJson, toolStateLabel, toolSummary } from '../src/chatTools.js'

test('buildTurns groups assistant, tool and answer into one turn per prompt', () => {
  const turns = buildTurns([
    { kind: 'user', content: 'hi', messageIndex: 0 },
    { kind: 'assistant', content: 'thinking', messageIndex: 1 },
    { kind: 'tool', name: 'shell', args: '{"command":"ls"}', content: 'a', messageIndex: 2 },
    { kind: 'assistant', content: 'answer', messageIndex: 3 },
    { kind: 'user', content: 'again', messageIndex: 4 },
  ])
  assert.equal(turns.length, 3)
  assert.equal(turns[0].kind, 'user')
  assert.equal(turns[1].kind, 'assistant')
  assert.equal(turns[1].entries.length, 3)
  assert.equal(turns[1].answer.item.content, 'answer')
  assert.equal(turns[2].kind, 'user')
  assert.equal(turns[1].key, 'assistant-1')
})

test('tool summaries and ask helpers survive malformed payloads', () => {
  assert.equal(parseToolJson('{bad'), null)
  assert.deepEqual(parseToolJson('[1]'), null)
  assert.equal(toolSummary('shell', '{"command":"go test"}'), 'go test')
  assert.equal(toolSummary('read_file', '{"path":"a.go"}'), 'a.go')
  assert.equal(toolSummary('grep', '{"pattern":"foo","path":"web"}'), 'foo · web')
  assert.equal(toolSummary('git', '{"args":"status"}'), 'status')
  assert.equal(toolSummary('custom', '{"x":7,"y":"first"}'), 'first')
  assert.equal(toolSummary('read_file', ''), '')
  assert.equal(toolStateLabel('running'), 'Running')
  assert.equal(toolStateLabel('failed'), 'Failed')
  assert.equal(toolStateLabel('done'), 'Done')
})

test('ask summary and answers normalize questions and failures', () => {
  const args = JSON.stringify({ title: 'Pick', questions: [{ id: 'q1', text: 'One?', options: [{ id: 'a', label: 'Alpha' }] }, { id: 'q2', text: 'Two?' }] })
  assert.equal(askSummary(args), '2 questions · Pick')
  const item = {
    args,
    content: JSON.stringify({ q1: { selected: ['a'] }, q2: { custom_text: 'custom' } }),
  }
  assert.deepEqual(askQuestions(item), [
    { id: 'q1', text: 'One?', answer: 'Alpha' },
    { id: 'q2', text: 'Two?', answer: 'custom' },
  ])
  assert.equal(askFailure('context canceled'), 'Question cancelled')
  assert.equal(askFailure('ERROR: boom'), 'boom')
})
