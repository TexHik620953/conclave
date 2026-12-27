import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import test from 'node:test'

test('UI styles use whole pixel values', () => {
  const src = fileURLToPath(new URL('../src/', import.meta.url))
  const violations = []
  for (const file of readdirSync(src, { recursive: true })) {
    if (!/\.(css|vue|js)$/.test(file)) continue
    const lines = readFileSync(join(src, file), 'utf8').split('\n')
    lines.forEach((line, i) => {
      for (const [value] of line.matchAll(/\d*\.\d+px\b/gi)) {
        violations.push(`${file}:${i + 1}: ${value}`)
      }
    })
  }
  assert.deepEqual(violations, [])
})
