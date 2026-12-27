import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'
import { join } from 'node:path'
import { assertTypography } from './design.mjs'

async function checkApproval(page, control, label) {
  let requests = 0
  let release
  const gate = new Promise(resolve => { release = resolve })
  await page.route('**/api/conclave/action', async route => {
    requests++
    await gate
    await route.fulfill({ status: 503, json: { error: `Approval failed ${label}` } })
  })
  await control.focus()
  assert.ok(await control.evaluate(el => el === document.activeElement))
  const sent = page.waitForRequest('**/api/conclave/action')
  await page.keyboard.press('Enter')
  await sent
  const disabled = await control.isDisabled()
  await control.evaluate(el => el.click())
  release()
  await page.getByText(`Approval failed ${label}`, { exact: true }).first().waitFor()
  assert.deepEqual({ disabled, requests }, { disabled: true, requests: 1 })
  assert.ok(await control.isEnabled())
  await page.unroute('**/api/conclave/action')
}

await runBrowser(async (page, host, project) => {
  const { workspace } = await openWorkspace(page, host, project)
  const banner = page.locator('.conclave-banner')
  const recovery = page.locator('.recovery-panel')
  for (const phase of ['completed', 'cancelled', 'failed', 'paused', 'planning', 'awaiting_approval']) {
    await page.goto(`${host}/workspaces/${workspace.slug}/team/${phase}`)
    await banner.locator('.conclave-phase').filter({ hasText: phase.replaceAll('_', ' ') }).waitFor()
    if (phase === 'planning') {
      await recovery.waitFor()
      continue
    }
    assert.equal(await recovery.count(), 0, phase)
    if (phase === 'awaiting_approval') {
      const planTasks = banner.locator('.plan-task')
      assert.match(await planTasks.first().innerText(), /Can edit: report.go/)
      assert.match(await planTasks.last().innerText(), /verifier · verify/i)
      assert.match(await planTasks.last().innerText(), /After: FIX/)
      const sizes = [[1280, 800], [390, 844], [320, 690]]
      for (const [width, height] of sizes) {
        // A pending scroll event can arrive after layout but before ResizeObserver.
        await page.evaluate(() => {
          window.addEventListener('resize', () => {
            document.querySelector('.chat-scroll').dispatchEvent(new Event('scroll'))
          }, { once: true })
        })
        await page.setViewportSize({ width, height })
        await assertTypography(banner)
        assert.ok(await banner.evaluate(el => el.scrollWidth <= el.clientWidth))
        await page.waitForFunction(() => {
          const button = document.querySelector('.banner-actions .primary').getBoundingClientRect()
          const transcript = document.querySelector('.chat-scroll').getBoundingClientRect()
          return button.top >= transcript.top && button.bottom <= transcript.bottom
        })
        if (process.env.CHAT_SHOTS) await page.screenshot({path: join(process.env.CHAT_SHOTS, `plan-${width}.png`), animations: 'disabled'})
      }
      await checkApproval(page, banner.locator('.banner-actions .primary'), 'team')
      assert.match(await banner.innerText(), /Approve only trusted projects/)
    }
    assert.doesNotMatch(await banner.innerText(), /Workers start after/)
    if (phase === 'failed' || phase === 'paused') {
      assert.match(await banner.innerText(), /Review needs attention/)
      await banner.getByText(phase === 'paused' ? 'Resume run' : 'Retry review').waitFor()
    }
    if (phase === 'completed') {
      await page.setViewportSize({ width: 1280, height: 800 })
      const preview = banner.getByRole('button', { name: 'Preview & apply' })
      await preview.focus()
      assert.ok(await preview.evaluate(el => el === document.activeElement))
      assert.ok(await banner.evaluate(el => el.scrollWidth <= el.clientWidth))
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
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto(`${host}/workspaces/${workspace.slug}/board`)
  const boardApprove = page.locator('.plan-approval-banner .primary')
  await boardApprove.waitFor()
  await checkApproval(page, boardApprove, 'board')

  // Replay a busy workspace with one active worker. No live agent is started.
  const busy = await (await page.request.get(`${host}/api/state?id=${workspace.id}`)).json()
  busy.state.busy = true
  busy.conclave.running = true
  busy.conclave.pending_plan = null
  const run = busy.conclave.run
  run.phase = 'running'
  run.tasks = [
    { board_id: 'DEMO-1', title: 'Read requirements', status: 'done' },
    { board_id: 'DEMO-2', title: 'Implement form validation', status: 'running', worker: 'coder' },
  ]
  busy.reconcile = { code: 'running', reason: '1 task(s) running with active lease', allowed_actions: ['pause', 'cancel'] }
  for (const pattern of ['**/api/workspace/open', '**/api/state?*']) {
    await page.route(pattern, route => route.fulfill({ json: busy }))
  }
  await page.goto(`${host}/workspaces/${workspace.slug}/team/awaiting_approval`)
  await banner.getByText('Pause run').waitFor()
  const progress = await banner.innerText()
  assert.match(progress, /1 of 2 accepted/)
  assert.match(progress, /Implement form validation/)
  assert.doesNotMatch(progress, /active lease/)
  assert.equal(await page.locator('.thinking, .stop-btn').count(), 0)
  assert.equal(await page.getByRole('button', { name: 'Cancel run' }).count(), 1)
  for (const [width, height] of [[1280, 800], [768, 800], [320, 690]]) {
    await page.setViewportSize({ width, height })
    await assertTypography(banner)
    assert.ok(await banner.evaluate(el => el.scrollWidth <= el.clientWidth))
    if (process.env.CHAT_SHOTS) await page.screenshot({path: join(process.env.CHAT_SHOTS, `running-${width}.png`), animations: 'disabled'})
  }
  await banner.getByRole('button', { name: 'View tasks' }).click()
  await page.waitForURL(`**/board?run=${run.id}`)
})
