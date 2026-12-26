import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import { chromium } from 'playwright-core'

const [host, root] = process.argv.slice(2)
const browser = await chromium.launch(process.env.CHROME_BIN
  ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
const page = await browser.newPage()
page.setDefaultTimeout(6000)
instrumentPage(page)
const errors = []
page.on('pageerror', e => errors.push(e.message))
try {
  const res = await page.request.post(host + '/api/workspace/open', { data: { path: root } })
  assert.ok(res.ok(), await res.text())
  const { workspace } = await res.json()
  const banner = page.locator('.conclave-banner')
  const recovery = page.locator('.recovery-panel')
  for (const phase of ['completed', 'cancelled', 'failed', 'paused', 'planning', 'awaiting_approval']) {
    await page.goto(`${host}/workspaces/${workspace.slug}/team/${phase}`)
    await banner.locator('.conclave-phase').filter({ hasText: phase }).waitFor()
    if (phase === 'planning') {
      await recovery.waitFor()
      continue
    }
    assert.equal(await recovery.count(), 0, phase)
    if (phase === 'awaiting_approval') {
      assert.match(await banner.locator('.plan-task').innerText(), /verifier · verify/i)
      assert.match(await banner.innerText(), /Approve only trusted projects/)
    }
    assert.doesNotMatch(await banner.innerText(), /Workers start after/)
    if (phase === 'failed' || phase === 'paused') {
      assert.match(await banner.innerText(), /Review needs attention/)
      await banner.getByText(phase === 'paused' ? 'Resume run' : 'Retry review').waitFor()
    }
    if (phase === 'completed') {
      await page.setViewportSize({ width: 390, height: 844 })
      await page.reload()
      await banner.getByText('conclave/demo/integration').waitFor()
      assert.match(await banner.innerText(), /1 accepted · 1 cancelled/)
      assert.match(await banner.innerText(), /Integration checks: passed/)
      assert.equal(await recovery.count(), 0)
      assert.equal(await page.getByRole('button', { name: /Continue|Retry last turn/ }).count(), 0)
      assert.match(await page.getByLabel('Message', { exact: true }).getAttribute('placeholder'), /next run/)
      assert.ok(await banner.evaluate(el => el.scrollWidth <= el.clientWidth))
    }
  }
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'team', errors)
  console.error(page.url(), await page.locator('body').innerText().catch(() => ''), e)
  throw e
} finally {
  await browser.close()
}
