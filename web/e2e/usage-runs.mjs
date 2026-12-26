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
  await page.locator('.tabs button').filter({ hasText: 'By run' }).click()
  const card = page.locator('.run-usage-card').first()
  await card.waitFor()
  assert.match(await card.locator('.run-usage-head').innerText(), /run_browser/)
  await card.locator('.run-usage-head').click()
  const body = card.locator('.run-usage-body')
  await body.waitFor()
  const text = await body.innerText()
  assert.match(text, /Calendar/i)
  assert.match(text, /Worker sum/i)
  assert.match(text, /Active union/i)
  assert.match(text, /Paused/i)
  assert.match(text, /Unclassified/i)
  assert.match(text, /8\.3%/)
  assert.match(text, /Metric task/)
  assert.match(text, /retry: output limit/)
  assert.match(text, /free\/model/)
  assert.match(text, /50 cached/)
  const exportRes = await page.request.get(`${host}/api/usage/export?id=${workspace.id}`)
  assert.ok(exportRes.ok())
  const exported = await exportRes.json()
  assert.ok(Array.isArray(exported.runs) && exported.runs.length === 1)
  assert.ok(!JSON.stringify(exported).includes('run_browser'), 'export must anonymize run IDs')
  for (const width of [1280, 800, 390]) {
    await page.setViewportSize({ width, height: 820 })
    const overflow = await page.locator('.usage-shell').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(overflow <= 1, `run usage overflow ${overflow}px at ${width}px`)
  }
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'usage-runs', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
