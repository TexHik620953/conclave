import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'

await runBrowser(async (page, host, project) => {
  await page.addInitScript(() => {
    window.__conclaveSockets = []
    window.WebSocket = class extends window.WebSocket {
      constructor(...args) {
        super(...args)
        window.__conclaveSockets.push(this)
      }
    }
  })
  const { workspace } = await openWorkspace(page, host, project)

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
  await page.locator('.sidebar-recent button').first().click()
  await page.waitForURL('**/chat/*')
  await page.locator('.chat-scroll').getByText('Message 119', { exact: true }).first().waitFor()
})
