import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import { chromium } from 'playwright-core'

const [host, project] = process.argv.slice(2)
const browser = await chromium.launch(process.env.CHROME_BIN
  ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
const errors = []
let lastPage = null

async function openChat(routeGo) {
  const context = await browser.newContext()
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  instrumentPage(page)
  lastPage = page
  page.on('pageerror', e => errors.push(e.message))
  const requests = []
  page.on('request', req => {
    const url = req.url()
    if (url.includes('/assets/')) requests.push(url.split('/').pop())
  })
  if (routeGo) await context.route('**/assets/go-*.js', route => route.abort())
  const res = await page.request.post(host + '/api/workspace/open', { data: { path: project } })
  assert.ok(res.ok(), await res.text())
  const { workspace } = await res.json()
  await page.goto(`${host}/workspaces/${workspace.slug}`)
  await page.locator('.markdown pre code').first().waitFor()
  return { context, page, requests }
}

try {
  const normal = await openChat(false)
  await normal.page.locator('.markdown pre code .hljs-keyword').first().waitFor()
  assert.ok(normal.requests.some(name => name.startsWith('go-')), `Go grammar chunk was not requested: ${normal.requests}`)
  for (const unwanted of ['php-', 'python-', 'ruby-', 'cpp-', 'sql-']) {
    assert.equal(normal.requests.some(name => name.startsWith(unwanted)), false, `unneeded grammar ${unwanted} requested: ${normal.requests}`)
  }
  await normal.context.close()

  const failed = await openChat(true)
  const text = await failed.page.locator('.markdown pre code').first().innerText()
  assert.match(text, /package main/)
  await failed.page.waitForTimeout(300)
  assert.match(await failed.page.locator('.markdown pre code').first().innerText(), /package main/)
  await failed.context.close()
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(lastPage, 'w4', errors)
  console.error(errors)
  throw e
} finally {
  await browser.close()
}
