import assert from 'node:assert/strict'
import { runBrowser, openWorkspace } from './browser.mjs'

const fixtureAgents = [
  {
    id: 'main', kind: 'chat', session_id: 'ses_chat', provider: 'ollama', model: 'qwen3.5:9b',
    phase: 'streaming', started_at: new Date(Date.now() - 65000).toISOString(), last_seen: new Date().toISOString(),
    input_tokens: 1200, output_tokens: 300, cached_tokens: 400, reasoning_tokens: 50,
    requests: 2, last_context: 800, context_window: 8192,
  },
  {
    id: 'worker_123', kind: 'worker', worker_id: 'coder', task_id: 'CNC-1', task_title: 'Fix usage card',
    provider: 'openrouter', model: 'deepseek/deepseek-chat', phase: 'tool', current_tool: 'shell',
    started_at: new Date(Date.now() - 305000).toISOString(), last_seen: new Date().toISOString(),
    input_tokens: 2000, output_tokens: 500, requests: 4, last_context: 2000, context_window: 128000,
  },
]
const fixtureLastAttempt = {
  task_id: 'CNC-7', task_title: 'Fix usage card', attempt_id: 'att_last', provider: 'fake', model: 'model',
  source: 'worker', input_tokens: 1200, output_tokens: 300, cached_tokens: 100, requests: 3, duration_ms: 4200,
  created_at: new Date().toISOString(),
}

await runBrowser(async (page, host, project) => {
  let currentAgents = fixtureAgents
  await page.route('**/api/agents**', route => route.fulfill({
    json: { agents: currentAgents, last_attempt: currentAgents.length ? null : fixtureLastAttempt },
  }))
  const { workspace } = await openWorkspace(page, host, project)
  await page.goto(`${host}/workspaces/${workspace.slug}/agents`)
  await page.locator('.agent-row').first().waitFor()

  assert.match(await page.locator('.page-head').innerText(), /2 running/)
  assert.equal((await page.locator('.agents-live').textContent()).trim(), 'Live')
  const cards = page.locator('.agent-row')
  assert.equal(await cards.count(), 2)

  const chat = cards.nth(0)
  const chatText = await chat.innerText()
  assert.match(chatText, /Chat agent/)
  assert.match(chatText, /qwen3\.5:9b/)
  assert.match(chatText, /800 \/ 8\.2k/)
  assert.match(chatText, /10%/)
  assert.match(chatText, /400 cached · 50 reasoning/)
  assert.match(chatText, /Streaming/)

  const worker = cards.nth(1)
  const workerText = await worker.innerText()
  assert.match(workerText, /coder/)
  assert.equal(await worker.locator('.agent-kind').textContent(), 'Worker')
  assert.match(workerText, /CNC-1/)
  assert.match(workerText, /deepseek\/deepseek-chat/)
  assert.match(workerText, /Tool · shell/)
  assert.match(workerText, /\d+m \d+s/)

  for (const width of [1280, 800, 320]) {
    await page.setViewportSize({ width, height: 820 })
    const overflow = await page.locator('.agents-shell').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(overflow <= 1, `agents overflow ${overflow}px at ${width}px`)
  }

  currentAgents = []
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await page.locator('.agents-empty').waitFor()
  const emptyText = await page.locator('.agents-empty').innerText()
  assert.match(emptyText, /No agents running/)
  const last = page.locator('.last-attempt-card')
  await last.waitFor()
  assert.match(await last.innerText(), /Last attempt/i)
  assert.match(await last.innerText(), /CNC-7/)
  assert.match(await last.innerText(), /fake\/model/)
  assert.match(await last.innerText(), /1\.2k in/)
  await last.getByRole('button', { name: 'Usage by run', exact: true }).click()
  await page.waitForURL('**/usage?group=runs')
  await page.getByRole('tab', { name: 'By run', selected: true }).waitFor()

  currentAgents = fixtureAgents
  await page.goto(`${host}/workspaces/${workspace.slug}/agents`)
  await page.locator('.agents-live').waitFor()
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await page.locator('.agent-row').first().waitFor()
  await page.locator('.agent-row').first().getByRole('button', { name: 'Profile', exact: true }).click()
  await page.waitForURL('**/settings/profiles')
})
