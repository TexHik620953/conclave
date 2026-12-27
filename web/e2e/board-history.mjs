import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'

await runBrowser(async (page, host, project, oldId, replacementId, conflictTaskId) => {
  const { workspace } = await openWorkspace(page, host, project)
  const wsId = workspace.id
  const base = `${host}/workspaces/${workspace.slug}/board`

  // Empty active columns open on the latest results instead of an empty board.
  await page.goto(base)
  await page.locator('.board-column.done .task-card').first().waitFor()
  assert.equal(await page.locator('.board-column.done .task-card').count(), 7)
  assert.match(await page.locator('.filter-chip.done').innerText(), /7/)
  assert.equal(await page.getByRole('button', { name: /^Done/ }).getAttribute('aria-pressed'), 'true')
  await page.locator('.task-card').filter({ hasText: 'Completed task 5' }).waitFor()
  await page.getByRole('button', { name: 'Start queue' }).click()
  await page.locator('.confirm-dialog').getByText(/No tasks are ready/).waitFor()
  await page.keyboard.press('Escape')
  await page.locator('.confirm-dialog').waitFor({ state: 'hidden' })

  // Cancelled tasks are reachable without knowing their URL.
  await page.getByRole('button', { name: /^Cancelled/ }).click()
  const cancelledCard = page.locator('.board-column.cancelled .task-card').filter({ hasText: 'Old replaced task' })
  await cancelledCard.waitFor()
  assert.equal(await page.locator('.board-column.cancelled .task-card').count(), 1)
  assert.match(await cancelledCard.innerText(), new RegExp('Replaced by\\s*' + replacementId))
  assert.match(await cancelledCard.innerText(), /superseded by replacement/)
  await page.waitForURL(/filter=cancelled/)

  // Replacement links work in both directions and the detail summary is visible.
  await cancelledCard.getByRole('button', { name: replacementId }).click()
  const detail = page.locator('.task-detail-backdrop')
  await detail.waitFor()
  assert.match(await detail.innerText(), new RegExp(oldId + ' · Old replaced task'))
  assert.match(await detail.innerText(), /REPLACES/i)
  const outcome = detail.locator('.detail-outcome')
  await outcome.locator('.outcome-text').waitFor()
  assert.match(await outcome.innerText(), /approved/i)
  assert.match(await outcome.innerText(), /passed/i)
  assert.match(await outcome.innerText(), /abc123de/)
  assert.match(await outcome.innerText(), /Implemented and verified/)
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })

  // Filter selection is stored in the URL and restored by Back.
  await page.getByRole('button', { name: /^Done/ }).click()
  await page.waitForURL(/filter=done/)
  await page.goBack()
  await page.locator('.board-column.cancelled .task-card').waitFor()
  assert.equal(await page.getByRole('button', { name: /^Cancelled/ }).getAttribute('aria-pressed'), 'true')

  // Closing a task returns to its filtered list. Back should leave the list
  // instead of reopening the dialog we just dismissed.
  await cancelledCard.click()
  await detail.waitFor()
  await page.keyboard.press('Escape')
  await page.waitForURL(base + '?filter=cancelled')
  await page.goBack()
  await page.waitForURL(base)
  await page.locator('.board-column.done .task-card').first().waitFor()

  // Run filter and reload restore the selection.
  await page.getByRole('button', { name: /^Done/ }).click()
  await page.getByLabel('Filter by run').click()
  await page.getByRole('option', { name: /run_alpha/ }).click()
  await page.waitForURL(/run=run_alpha/)
  await page.waitForFunction(() => document.querySelectorAll('.task-card').length === 1)
  assert.match(await page.locator('.task-card').innerText(), /Replacement task/)
  await page.reload()
  await page.locator('.task-card').filter({ hasText: 'Replacement task' }).waitFor()
  assert.equal(await page.locator('.task-card').count(), 1)
  assert.match(await page.getByRole('button', { name: 'Filter by run' }).innerText(), /run_alpha/)
  await page.getByLabel('Filter by run').click()
  await page.getByRole('option', { name: 'All runs' }).click()
  await page.waitForFunction(() => document.querySelectorAll('.task-card').length >= 6)

  // Allowed transitions come from the API, not a duplicated UI table.
  const boardApi = await (await page.request.get(`${host}/api/board?id=${wsId}`)).json()
  const firstDone = boardApi.tasks.find(t => t.title === 'Completed task 1')
  assert.deepEqual(firstDone.allowed_transitions, ['ready'])
  await page.getByRole('button', { name: `Actions for ${firstDone.id}` }).click()
  const menu = page.locator('.card-actions-menu')
  await menu.waitFor()
  assert.equal(await menu.getByRole('menuitem').count(), 1)
  assert.match(await menu.innerText(), /Reopen/)
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })

  // A stale revision receives 409, refreshes the snapshot and explains the change.
  const detailApi = await (await page.request.get(`${host}/api/board/task/detail?id=${wsId}&task=${conflictTaskId}`)).json()
  await page.locator(`.task-card[data-task-id="${conflictTaskId}"]`).click()
  await detail.waitFor()
  const moved = await page.request.post(`${host}/api/board/transition`, {
    data: { id: wsId, operation_id: 'e2e-reopen-task', task_id: conflictTaskId, status: 'ready', revision: detailApi.task.revision },
  })
  assert.ok(moved.ok(), await moved.text())
  await detail.getByRole('button', { name: 'Reopen', exact: true }).click()
  await page.locator('.toast').filter({ hasText: 'Task changed on the server' }).waitFor()
  await detail.locator('.status-pill').filter({ hasText: /ready/i }).first().waitFor()
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })

  // List layout remains available next to Kanban on a narrow screen.
  await page.getByRole('button', { name: 'Dismiss notification' }).first().click()
  await page.getByRole('button', { name: 'Recent notifications' }).click()
  await page.locator('.notice-list').getByText(/Task changed on the server/).waitFor()
  await page.getByRole('button', { name: 'Clear notifications' }).click()
  await page.getByText('No recent notifications.').waitFor()
  await page.keyboard.press('Escape')
  await page.setViewportSize({ width: 390, height: 820 })
  await page.getByRole('button', { name: /^Done/ }).click()
  await page.getByRole('button', { name: 'List view' }).click()
  await page.locator('.board-list-row').first().waitFor()
  assert.ok(await page.locator('.board-list-row').count() >= 6)
  assert.equal(await detail.count(), 0)
  await page.locator('.board-list-row').first().click()
  await detail.waitFor()
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })
  await page.getByRole('button', { name: 'Kanban view' }).click()
  await page.locator('.board-columns').waitFor()
  const overflow = await page.locator('.board-shell').evaluate(el => el.scrollWidth - el.clientWidth)
  assert.ok(overflow <= 1, `narrow board overflow ${overflow}px`)

  // Direct task link: focus starts inside the dialog, Tab stays trapped, inert
  // background blocks page controls, Escape closes and returns to the heading.
  await page.setViewportSize({ width: 1280, height: 820 })
  await page.goto(`${base}/${replacementId}`)
  await detail.waitFor()
  assert.equal(await page.evaluate(() => document.querySelector('.app-shell').hasAttribute('inert')), true)
  assert.equal(await page.evaluate(() => document.querySelector('.task-detail-modal').contains(document.activeElement)), true)
  for (let i = 0; i < 8; i++) {
    await page.keyboard.press(i % 2 ? 'Shift+Tab' : 'Tab')
    assert.equal(await page.evaluate(() => document.querySelector('.task-detail-modal').contains(document.activeElement)), true, `Tab ${i + 1} escaped dialog`)
  }
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })
  await page.waitForFunction(() => document.activeElement?.id === 'board-title')
  assert.equal(await page.evaluate(() => document.querySelector('.app-shell').hasAttribute('inert')), false)
})
