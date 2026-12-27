import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'

await runBrowser(async (page, host, project, taskId) => {
  const { workspace } = await openWorkspace(page, host, project)
  async function checkLayout(group) {
    for (const width of [320, 800, 1280]) {
      await page.setViewportSize({ width, height: 820 })
      const clipped = await page.locator('.usage-shell, .usage-num').evaluateAll(
        items => items.filter(el => el.scrollWidth > el.clientWidth + 1).map(el => el.className))
      assert.deepEqual(clipped, [], `${group} at ${width}px`)
    }
  }
  await page.goto(`${host}/workspaces/${workspace.slug}/usages`)
  await page.locator('.usage-table .usage-row:not(.head)').first().waitFor()
  await page.waitForURL('**/usage')
  await page.getByRole('heading', { name: 'Usage', exact: true }).waitFor()

  const totals = page.locator('.usage-totals > div')
  const total = async () => (await totals.first().locator('b').innerText()).replace(/\D/g, '')
  assert.equal(await total(), '3150')
  assert.match(await totals.nth(1).innerText(), /400 cached · 16%/)
  assert.equal(await totals.nth(2).locator('b').innerText(), '650')
  assert.match(await totals.nth(2).innerText(), /50 reasoning/)
  assert.equal(await totals.nth(3).locator('b').innerText(), '7')

  const rows = page.locator('.usage-table .usage-row:not(.head)')
  assert.equal(await rows.count(), 2)
  assert.ok(!(await page.locator('.usage-table').innerText()).includes('Context'), 'usage table should not show transient context')
  const firstRow = rows.nth(0)
  assert.equal(await firstRow.locator('.share b').innerText(), '81%')
  assert.match(await firstRow.innerText(), /2\.0k/)
  assert.match(await firstRow.locator('.usage-num[data-label="Input"]').innerText(), /400 cached/)
  assert.match(await firstRow.locator('.usage-num[data-label="Output"]').innerText(), /50 reasoning/)
  assert.match(await firstRow.locator('.usage-num[data-label="Requests"]').innerText(), /6/)
  assert.match(await firstRow.locator('.usage-num[data-label="Sessions"]').innerText(), /2 tasks/)
  const secondRow = rows.nth(1)
  assert.match(await secondRow.innerText(), /second/)
  await secondRow.getByRole('button', { name: 'Find sessions using second' }).click()
  await page.locator('.session-usage-card').first().waitFor()
  assert.equal(await page.locator('.session-usage-card').count(), 1)
  await page.getByRole('tab', { name: 'By model' }).click()
  await rows.first().waitFor()
  await checkLayout('models')

  // Hold a request open while changing tabs. A late error for By run must
  // not replace the current session metrics or mark the workspace stale.
  let release
  const gate = new Promise(resolve => { release = resolve })
  const runs = '**/api/usage?*group=runs'
  await page.route(runs, async route => {
    await gate
    await route.fulfill({ status: 503, json: { error: 'Old run request failed' } })
  }, { times: 1 })
  const sent = page.waitForRequest(runs)
  await page.getByRole('tab', { name: 'By run' }).click()
  await sent
  await page.getByRole('tab', { name: 'By session' }).click()
  await page.locator('.session-usage-card').first().waitFor()
  const staleResponse = page.waitForResponse(runs)
  release()
  await (await staleResponse).finished()
  await page.waitForURL('**/usage?group=sessions')
  assert.equal(await page.locator('.session-usage-card').count(), 3)
  assert.equal(await page.locator('.usage-alert').count(), 0)
  await page.reload()
  await page.getByRole('tab', { name: 'By session', selected: true }).waitFor()

  const firstSession = page.locator('.session-usage-card').nth(0)
  assert.equal(await firstSession.locator('.session-name b').innerText(), 'Refactor settings')
  const subtitle = await firstSession.locator('.session-name small').innerText()
  assert.ok(!subtitle.includes('ses_'), 'session id should be hidden when a title exists')
  assert.match(subtitle, /1 task/)
  await firstSession.locator('.session-usage-head').click()
  const breakdown = firstSession.locator('.session-model-row:not(.head)')
  await breakdown.first().waitFor()
  assert.equal(await breakdown.count(), 2)
  assert.match(await breakdown.first().innerText(), /1\.2k\s+400 cached/)
  assert.ok((await firstSession.innerText()).includes(taskId))

  const secondSession = page.locator('.session-usage-card').nth(1)
  assert.equal(await secondSession.locator('.session-name b').innerText(), 'Fix history')
  const queue = page.locator('.session-usage-card').nth(2)
  assert.equal(await queue.locator('.session-name b').innerText(), 'Queue / unassigned')
  await queue.locator('.session-usage-head').click()
  assert.match(await queue.innerText(), /T-9/)
  await checkLayout('sessions')

  await page.getByRole('tab', { name: 'By run' }).click()
  const card = page.locator('.run-usage-card').filter({ hasText: 'Refactor settings' })
  await card.locator('.run-usage-head').click()
  const text = await card.locator('.run-usage-body').innerText()
  assert.equal(await total(), '720')
  assert.match(text, /Active time/i)
  assert.match(text, /8\.3%/)
  assert.match(text, /Metric task/)
  assert.match(text, /retry: output limit/)
  assert.match(text, /fake\/model/)
  assert.match(text, /50 cached/)
  await checkLayout('runs')
  await page.getByLabel('Usage period').click()
  await page.getByRole('option', { name: 'Last 7 days' }).click()
  await page.waitForURL(/days=7/)
  await card.locator('.run-usage-head').click()
  await card.getByRole('button', { name: taskId, exact: true }).click()
  await page.getByRole('dialog', { name: 'Metric task', exact: true }).waitFor()
  await page.goBack()
  assert.match(await page.getByLabel('Usage period').innerText(), /Last 7 days/)
  const exported = await (await page.request.get(`${host}/api/usage/export?id=${workspace.id}`)).json()
  assert.equal(exported.runs.length, 1)
  assert.ok(!JSON.stringify(exported).includes('run_browser'), 'export must anonymize run IDs')
})
