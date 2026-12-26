import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import { chromium } from 'playwright-core'

const [host, project] = process.argv.slice(2)
const browser = await chromium.launch(process.env.CHROME_BIN
  ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
const context = await browser.newContext()
await context.addInitScript(() => {
  const Native = window.WebSocket
  window.__conclaveSockets = []
  window.WebSocket = class extends Native {
    constructor(...args) {
      super(...args)
      window.__conclaveSockets.push(this)
    }
  }
})
const page = await context.newPage()
page.setDefaultTimeout(8000)
instrumentPage(page)
const errors = []
page.on('pageerror', e => errors.push(e.message))

try {
  const res = await page.request.post(host + '/api/workspace/open', { data: { path: project } })
  assert.ok(res.ok(), await res.text())
  const { workspace } = await res.json()

  await page.goto(`${host}/workspaces/${workspace.slug}`)
  await page.locator('.connection .on').waitFor({ state: 'attached' })
  await page.getByText('Message 119', { exact: true }).first().waitFor()
  await page.locator('.load-older-row button').waitFor()
  await page.locator('.load-older-row button').click()
  await page.getByText('Message 0', { exact: true }).first().waitFor()
  assert.equal(await page.locator('.load-older-row').count(), 0)

  const oldest = page.locator('.msg.user').filter({ hasText: 'Message 0' })
  await oldest.locator('.user-actions').getByText('Revert').click()
  await page.getByRole('button', { name: 'Revert to input' }).waitFor()
  await page.getByRole('button', { name: 'Cancel' }).click()

  // A board mutation made while the event socket is down must be picked up after reconnect.
  await page.goto(`${host}/workspaces/${workspace.slug}/board`)
  await page.locator('.connection .on').waitFor({ state: 'attached' })
  await page.evaluate(() => window.__conclaveSockets.forEach(ws => ws.close()))
  await page.locator('.connection .on').waitFor({ state: 'detached' })
  const created = await fetch(host + '/api/board/task', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: workspace.id, operation_id: 'e2e-w2-reconnect', task: { title: 'Reconnect task', complexity: 1, priority: 3, status: 'ready' } }),
  })
  assert.ok(created.ok, await created.text())
  await page.locator('.connection .on').waitFor({ state: 'attached' })
  await page.locator('.task-card').filter({ hasText: 'Reconnect task' }).waitFor()
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'w2', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
