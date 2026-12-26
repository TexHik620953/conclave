import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

export function instrumentPage(page) {
  if (!page || page.__conclaveRequests) return page
  page.__conclaveRequests = []
  page.on('request', request => {
    try {
      const url = new URL(request.url())
      page.__conclaveRequests.push(url.origin + url.pathname)
    } catch {}
  })
  return page
}

export async function dumpFailure(page, name, errors = []) {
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
    requests: page?.__conclaveRequests || [],
  }, null, 2))
}
