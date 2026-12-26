import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import { chromium } from 'playwright-core'

const [host, project] = process.argv.slice(2)
const browser = await chromium.launch(process.env.CHROME_BIN
  ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
const page = await browser.newPage()
page.setDefaultTimeout(8000)
instrumentPage(page)
const errors = []
page.on('pageerror', e => errors.push(e.message))

try {
  const res = await page.request.post(host + '/api/workspace/open', { data: { path: project } })
  assert.ok(res.ok(), await res.text())
  const { workspace } = await res.json()
  await page.goto(`${host}/workspaces/${workspace.slug}/usage`)
  await page.locator('.usage-shell').waitFor()
  await page.locator('.usage-table .usage-row:not(.head)').first().waitFor()

  const totals = page.locator('.usage-totals > div')
  assert.equal(await totals.nth(0).locator('b').innerText(), '2.5k')
  assert.match(await totals.nth(0).innerText(), /400 cached/)
  assert.equal(await totals.nth(1).locator('b').innerText(), '650')
  assert.match(await totals.nth(1).innerText(), /50 reasoning/)
  assert.equal(await totals.nth(2).locator('b').innerText(), '7')
  assert.equal(await totals.nth(3).locator('b').innerText(), '2')

  const rows = page.locator('.usage-table .usage-row:not(.head)')
  assert.equal(await rows.count(), 2)
  assert.ok(!(await page.locator('.usage-table').innerText()).includes('Context'), 'usage table should not show transient context')
  const firstRow = rows.nth(0)
  assert.match(await firstRow.innerText(), /model/)
  assert.match(await firstRow.innerText(), /2\.0k/)
  assert.match(await firstRow.locator('.usage-num[data-label="Input"]').innerText(), /400 cached/)
  assert.match(await firstRow.locator('.usage-num[data-label="Output"]').innerText(), /50 reasoning/)
  assert.match(await firstRow.locator('.usage-num[data-label="Requests"]').innerText(), /6/)
  assert.match(await firstRow.locator('.usage-num[data-label="Sessions"]').innerText(), /2 tasks/)
  const secondRow = rows.nth(1)
  assert.match(await secondRow.innerText(), /second/)
  assert.match(await secondRow.locator('.usage-num[data-label="Sessions"]').innerText(), /^1$/)

  await page.locator('.tabs button').filter({ hasText: 'By session' }).click()
  await page.locator('.session-usage-card').first().waitFor()
  assert.equal(await page.locator('.session-usage-card').count(), 3)

  const firstSession = page.locator('.session-usage-card').nth(0)
  assert.equal(await firstSession.locator('.session-name b').innerText(), 'Refactor settings')
  const subtitle = await firstSession.locator('.session-name small').innerText()
  assert.ok(!subtitle.includes('ses_'), 'session id should be hidden when a title exists')
  assert.match(subtitle, /1 task/)
  await firstSession.locator('.session-usage-head').click()
  await firstSession.locator('.session-model-row:not(.head)').first().waitFor()
  assert.equal(await firstSession.locator('.session-model-row:not(.head)').count(), 2)
  assert.match(await firstSession.locator('.session-model-row:not(.head)').first().innerText(), /model/)
  assert.match(await firstSession.locator('.session-model-row:not(.head)').first().innerText(), /1\.2k/)
  assert.match(await firstSession.locator('.session-model-row:not(.head)').first().innerText(), /400 cached/)
  assert.ok(!(await firstSession.innerText()).includes('Context'), 'session usage should not show transient context')
  assert.match(await firstSession.innerText(), /CNC-1/)

  const secondSession = page.locator('.session-usage-card').nth(1)
  assert.equal(await secondSession.locator('.session-name b').innerText(), 'Fix history')
  const queue = page.locator('.session-usage-card').nth(2)
  assert.equal(await queue.locator('.session-name b').innerText(), 'Queue / unassigned')
  await queue.locator('.session-usage-head').click()
  assert.match(await queue.innerText(), /T-9/)

  for (const width of [1280, 800, 390]) {
    await page.setViewportSize({ width, height: 820 })
    await page.locator('.tabs button').filter({ hasText: 'By model' }).click()
    await page.locator('.usage-table').waitFor()
    const modelOverflow = await page.locator('.usage-shell').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(modelOverflow <= 1, `models overflow ${modelOverflow}px at ${width}px`)
    await page.locator('.tabs button').filter({ hasText: 'By session' }).click()
    await page.locator('.session-usage-card').first().waitFor()
    const sessionOverflow = await page.locator('.usage-shell').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(sessionOverflow <= 1, `sessions overflow ${sessionOverflow}px at ${width}px`)
  }
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'usage', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
