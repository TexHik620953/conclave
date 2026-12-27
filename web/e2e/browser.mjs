import assert from 'node:assert/strict'
import { mkdirSync, writeFileSync } from 'node:fs'
import { basename, join } from 'node:path'
import { chromium } from 'playwright-core'

// Go supplies an isolated server, the project path and optional fixture IDs.
export async function runBrowser(scenario) {
  const browser = await chromium.launch(process.env.CHROME_BIN
    ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } })
  const errors = []
  const requests = []
  context.setDefaultTimeout(8000)
  context.on('weberror', err => errors.push(err.error().message))
  context.on('request', request => {
    const url = new URL(request.url())
    requests.push(url.origin + url.pathname)
  })
  const page = await context.newPage()
  try {
    await scenario(page, ...process.argv.slice(2))
    assert.deepEqual(errors, [])
  } catch (e) {
    const name = basename(process.argv[1], '.mjs')
    await dumpFailure(page, name, errors, requests)
    console.error(page.url(), await page.locator('body').innerText().catch(() => ''), errors)
    throw e
  } finally {
    await browser.close()
  }
}

export async function openWorkspace(page, host, project) {
  const res = await page.request.post(host + '/api/workspace/open', { data: { path: project } })
  assert.ok(res.ok(), await res.text())
  return res.json()
}

async function dumpFailure(page, name, errors, requests) {
  const dir = process.env.E2E_ARTIFACTS_DIR
  if (!dir) return
  mkdirSync(dir, { recursive: true })
  let url = ''
  try { url = page.url() } catch {}
  try {
    await page.screenshot({ path: join(dir, `${name}.png`) })
  } catch {}
  writeFileSync(join(dir, `${name}.json`), JSON.stringify({
    page: name,
    url,
    errors,
    requests,
  }, null, 2))
}
