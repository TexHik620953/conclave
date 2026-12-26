import assert from 'node:assert/strict'
import { dumpFailure, instrumentPage } from './failure.mjs'
import { chromium } from 'playwright-core'

const [host, project, projectId, taskId] = process.argv.slice(2)
const browser = await chromium.launch(process.env.CHROME_BIN
  ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
const page = await browser.newPage()
page.setDefaultTimeout(8000)
instrumentPage(page)
const errors = []
page.on('pageerror', e => errors.push(e.message))

try {
  const opened = await page.request.post(host + '/api/workspace/open', { data: { path: project } })
  assert.ok(opened.ok(), await opened.text())
  const payload = await opened.json()
  const workspace = payload.workspace
  assert.equal(workspace.project_binding.status, 'needs_binding')
  assert.equal(workspace.project.id, '')
  assert.equal(workspace.project_binding.candidates[0].id, projectId)
  assert.equal(workspace.project_binding.candidates[0].task_count, 1)
  assert.equal(payload.counters.board, 0)

  await page.goto(`${host}/workspaces/${workspace.slug}/board`)
  await page.getByRole('heading', { name: 'Project history needs confirmation' }).waitFor()
  const banner = page.locator('.project-binding-banner')
  await banner.waitFor()
  await banner.getByRole('button', { name: 'Review projects' }).click()
  const dialog = page.locator('.binding-dialog')
  await dialog.waitFor()
  assert.match(await dialog.innerText(), new RegExp(projectId))
  assert.match(await dialog.innerText(), /1 task/)
  await dialog.getByRole('button', { name: 'Link this folder' }).click()
  await dialog.waitFor({ state: 'hidden' })
  await banner.waitFor({ state: 'hidden' })

  const card = page.locator(`.task-card[data-task-id="${taskId}"]`)
  await card.waitFor()
  assert.match(await card.innerText(), /history from another disk/i)

  const state = await (await page.request.get(`${host}/api/state?id=${workspace.id}`)).json()
  assert.equal(state.workspace.project_binding.status, 'linked')
  assert.equal(state.workspace.project.id, projectId)
  const board = await (await page.request.get(`${host}/api/board?id=${workspace.id}`)).json()
  assert.equal(board.project_binding.status, 'linked')
  assert.equal(board.project.id, projectId)
  assert.equal(board.tasks.length, 1)
  assert.equal(board.tasks[0].id, taskId)
  assert.equal(board.queue.running, false)

  await page.reload()
  await page.locator(`.task-card[data-task-id="${taskId}"]`).waitFor()
  assert.equal(await page.locator('.project-binding-banner').count(), 0)
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'binding', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
