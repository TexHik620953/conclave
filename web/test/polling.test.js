import { test } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import assert from 'node:assert/strict'
import { createPoller } from '../src/polling.js'

test('poller coalesces concurrent triggers and stops when inactive', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  let hidden = false
  let calls = 0
  let release
  const poller = createPoller({
    interval: 20,
    run: async () => {
      calls++
      if (calls === 1) await new Promise(resolve => { release = resolve })
      return true
    },
    hidden: () => hidden,
  })
  poller.start(true)
  poller.trigger()
  poller.trigger()
  assert.equal(calls, 1)
  release()
  await setImmediate()
  t.mock.timers.tick(0)
  assert.equal(calls, 2, 'one deferred run after the in-flight read')
  // Hidden tab cancels scheduled polling and does not run network reads.
  hidden = true
  poller.visibility()
  await setImmediate()
  t.mock.timers.tick(100)
  assert.equal(calls, 2)
  hidden = false
  poller.visibility()
  await setImmediate()
  assert.equal(calls, 3)
  poller.stop()
  t.mock.timers.tick(100)
  assert.equal(calls, 3, 'stop clears timers')
})

test('poller backs off after failures and resets after success', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 0 })
  const times = []
  const poller = createPoller({
    interval: 20,
    maxBackoff: 80,
    run: async () => {
      times.push(Date.now())
      return times.length >= 3
    },
  })
  poller.start(true)
  for (let i = 0; i < 14; i++) {
    await setImmediate()
    t.mock.timers.tick(10)
  }
  poller.stop()
  assert.deepEqual(times, [0, 40, 120, 140])
})
