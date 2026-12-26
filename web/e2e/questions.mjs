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
  const wsId = workspace.id
  await page.goto(`${host}/workspaces/${workspace.slug}/questions`)
  await page.locator('.question-card').first().waitFor()

  assert.match(await page.locator('.page-head').innerText(), /2 open · 3 total/)
  assert.equal((await page.locator('.agents-live').textContent()).trim(), 'Live')
  const columns = page.locator('.question-column')
  assert.equal(await columns.count(), 4)
  assert.equal(await columns.nth(0).locator('.question-card').count(), 2)
  assert.equal(await columns.nth(3).locator('.question-card').count(), 1)

  const pendingCard = columns.nth(0).locator('.question-card').filter({ hasText: 'Choose the API shape' })
  await pendingCard.locator('.question-head').click()
  await pendingCard.locator('.question-body').waitFor()
  const cardText = await pendingCard.innerText()
  assert.match(cardText, /decision/)
  assert.match(cardText, /Choose the API shape/)
  assert.match(cardText, /Task context text/)
  assert.match(cardText, /Agent context text/)
  assert.match(cardText, /Open board task/)
  assert.ok(!/q_\w+/.test(cardText), 'raw question id should not be visible in the card body')

  const submit = pendingCard.getByRole('button', { name: 'Submit answers' })
  assert.ok(await submit.isDisabled())
  await pendingCard.locator('.question-options label').filter({ hasText: 'REST' }).locator('input').check()
  await pendingCard.locator('.custom-answer').fill('because it is simple')
  assert.ok(await submit.isEnabled())
  await submit.click()
  await page.getByText('Answers submitted').waitFor()

  const answeredMe = columns.nth(2).locator('.question-card').filter({ hasText: 'Choose the API shape' })
  await answeredMe.waitFor()
  assert.match(await answeredMe.locator('.question-status').innerText(), /Answered by me/i)
  await answeredMe.locator('.question-head').click()
  assert.match(await answeredMe.innerText(), /REST/)
  assert.match(await answeredMe.innerText(), /because it is simple/)

  const apiAfter = await (await page.request.get(`${host}/api/questions?id=${wsId}`)).json()
  const answeredSet = apiAfter.questions.find(q => q.title === 'Choose the API shape')
  assert.equal(answeredSet.status, 'answered')
  assert.equal(answeredSet.answered_by, 'human')
  assert.deepEqual(answeredSet.questions.find(q => q.id === 'shape').selected, ['rest'])
  assert.equal(answeredSet.questions.find(q => q.id === 'why').custom_text, 'because it is simple')

  // Answering a second set through the API must update the open board via websocket events.
  const second = apiAfter.questions.find(q => q.title === 'Select logging')
  const answerRes = await page.request.post(`${host}/api/questions/answer`, {
    data: { id: wsId, operation_id: 'e2e-answer-second', set_id: second.id, answers: { logs: { id: 'logs', selected: ['pretty'] } } },
  })
  assert.ok(answerRes.ok(), await answerRes.text())
  await columns.nth(2).locator('.question-card').filter({ hasText: 'Select logging' }).waitFor()

  const answeredAI = columns.nth(3).locator('.question-card').filter({ hasText: 'Already answered' })
  await answeredAI.getByRole('button', { name: 'Delete', exact: true }).click()
  await answeredAI.getByRole('button', { name: 'Confirm delete', exact: true }).click()
  await answeredAI.waitFor({ state: 'detached' })
  assert.equal(await columns.nth(3).locator('.question-card').count(), 0)

  for (const width of [1280, 800, 390]) {
    await page.setViewportSize({ width, height: 820 })
    const overflow = await page.locator('.questions-shell').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(overflow <= 1, `questions overflow ${overflow}px at ${width}px`)
  }
  // A question can return to its board task card.
  await page.setViewportSize({ width: 1280, height: 820 })
  if (!(await answeredMe.locator('.question-body').isVisible())) await answeredMe.locator('.question-head').click()
  await answeredMe.getByRole('button', { name: 'Open board task' }).click()
  const detail = page.locator('.task-detail-backdrop')
  await detail.waitFor()
  assert.match(await detail.innerText(), /Implement feature/)
  await page.keyboard.press('Escape')
  await detail.waitFor({ state: 'hidden' })
  assert.deepEqual(errors, [])
} catch (e) {
  await dumpFailure(page, 'questions', errors)
  console.error(page.url(), await page.locator('body').innerText(), errors)
  throw e
} finally {
  await browser.close()
}
