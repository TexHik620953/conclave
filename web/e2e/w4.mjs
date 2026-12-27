import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'

await runBrowser(async (page, host, project) => {
  const { workspace } = await openWorkspace(page, host, project)
  const requests = []
  page.on('request', req => {
    const url = req.url()
    if (url.includes('/assets/')) requests.push(url.split('/').pop())
  })
  await page.goto(`${host}/workspaces/${workspace.slug}`)
  const code = page.locator('.markdown pre code').first()
  await code.locator('.hljs-keyword').first().waitFor()
  assert.ok(requests.some(name => name.startsWith('go-')), `Go grammar chunk was not requested: ${requests}`)
  for (const unwanted of ['php-', 'python-', 'ruby-', 'cpp-', 'sql-']) {
    assert.ok(!requests.some(name => name.startsWith(unwanted)), `unneeded grammar ${unwanted} requested: ${requests}`)
  }

  await page.route('**/assets/go-*.js', route => route.abort())
  const failed = page.waitForEvent('requestfailed', req => /\/assets\/go-.*\.js$/.test(req.url()))
  await page.reload()
  await failed
  assert.match(await code.innerText(), /package main/)
  assert.equal(await code.locator('.hljs-keyword').count(), 0)
})
