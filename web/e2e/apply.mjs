import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import fs from 'node:fs'
import path from 'node:path'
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
  await page.goto(`${host}/workspaces/${workspace.slug}/team/apply`)
  const banner = page.locator('.conclave-banner')
  await banner.locator('.conclave-phase').filter({ hasText: 'completed' }).waitFor()
  assert.match(await banner.innerText(), /Integration checks: not recorded/)
  assert.match(await banner.innerText(), /Changes not applied yet/)
  await banner.getByRole('button', { name: 'Preview & apply' }).click()
  const dialog = page.locator('.apply-dialog')
  await dialog.waitFor()
  await dialog.getByText('Files changed (1)').waitFor()
  assert.match(await dialog.innerText(), /result\.txt/)
  assert.match(await dialog.innerText(), /\+applied result/)
  assert.match(await dialog.innerText(), /not recorded/)
  assert.match(await dialog.innerText(), /Reverify merged result/)
  await dialog.getByRole('button', { name: 'Reverify merged result' }).click()
  const applyButton = dialog.getByRole('button', { name: 'Apply changes' })
  await applyButton.waitFor()
  assert.match(await dialog.innerText(), /unverified/)
  assert.ok(await applyButton.isDisabled(), 'unverified apply must require checkbox confirmation')
  await dialog.locator('.apply-confirm input[type="checkbox"]').check()
  assert.ok(await applyButton.isEnabled())
  await applyButton.click()
  await dialog.waitFor({ state: 'hidden' })
  await banner.getByText(/Applied:/).waitFor()
  assert.equal(await banner.getByText('Changes not applied yet').count(), 0)
  assert.equal(fs.readFileSync(path.join(project, 'result.txt'), 'utf8'), 'applied result\n')

  const api = await (await page.request.get(`${host}/api/conclave/preview?id=${workspace.id}&run_id=run_apply_browser`)).json()
  assert.equal(api.preview.already_applied, true)
  assert.equal(api.preview.application_status, 'applied')

  // Reopening the preview after application is safe and explains the state.
  await banner.getByRole('button', { name: 'Preview & apply' }).click()
  await dialog.waitFor()
  await dialog.getByText(/already applied/i).first().waitFor()
  assert.equal(await dialog.getByRole('button', { name: 'Apply changes' }).count(), 0)
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'apply', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
