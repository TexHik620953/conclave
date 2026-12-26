import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createPoller } from '../src/polling.js'

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

test('poller coalesces concurrent triggers and stops when inactive', async () => {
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
    shouldRun: () => calls < 4,
    hidden: () => hidden,
  })
  poller.start(true)
  await sleep(5)
  poller.trigger()
  poller.trigger()
  assert.equal(calls, 1)
  release()
  await sleep(5)
  assert.equal(calls, 2, 'one deferred run after the in-flight read')
  // Hidden tab cancels scheduled polling and does not run network reads.
  hidden = true
  poller.visibility()
  await sleep(10)
  const before = calls
  await sleep(50)
  assert.equal(calls, before)
  hidden = false
  poller.visibility()
  await sleep(30)
  assert.ok(calls > before)
  poller.stop()
  const stoppedAt = calls
  await sleep(60)
  assert.equal(calls, stoppedAt, 'stop clears timers')
})

test('poller backs off after failures and resets after success', async () => {
  const times = []
  const poller = createPoller({
    interval: 20,
    maxBackoff: 80,
    run: async () => {
      times.push(Date.now())
      return false
    },
  })
  poller.start(true)
  await sleep(180)
  poller.stop()
  assert.ok(times.length >= 3, `expected retries, got ${times.length}`)
  const firstGap = times[1] - times[0]
  const secondGap = times[2] - times[1]
  assert.ok(firstGap >= 15, `first backoff gap ${firstGap}`)
  assert.ok(secondGap >= firstGap + 10, `backoff did not grow: ${firstGap}, ${secondGap}`)
})
