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
  const button = name => page.getByRole('button', { name, exact: true })
  // Capture the exact browser payload without replacing the user's clipboard.
  await page.evaluate(() => { navigator.clipboard.writeText = async value => { window.copied = value } })
  const copied = () => page.evaluate(() => window.copied)
  await button('Wrap code').first().click()
  await page.locator('.markdown pre.wrapped').waitFor()
  await button('Copy code').first().click()
  assert.equal(await copied(), await code.textContent())
  await button('Collapse code').click()
  assert.equal(await page.locator('.markdown pre').last().isVisible(), false)
  await button('Copy table').click()
  assert.equal(await copied(), 'File\tStatus\nmain.go\tOK')
  assert.equal(await page.locator('.markdown img, .markdown a[href], .markdown button:has-text("literal")').count(), 0)
  await button('Source').click()
  assert.match(await page.locator('.message-source').textContent(), /```go\npackage main/)
  await button('Preview').click()
  await code.locator('.hljs-keyword').first().waitFor()

  await page.route('**/assets/go-*.js', route => route.abort())
  const failed = page.waitForEvent('requestfailed', req => /\/assets\/go-.*\.js$/.test(req.url()))
  await page.reload()
  await failed
  assert.match(await code.innerText(), /package main/)
  assert.equal(await code.locator('.hljs-keyword').count(), 0)
})
