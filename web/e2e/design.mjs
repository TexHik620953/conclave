import assert from 'node:assert/strict'

// Inspect text and form controls after the web font loads. Grid tracks,
// percentages and glyph advances may legitimately land between CSS pixels.
export async function assertTypography(root) {
  const issues = await root.evaluate(async container => {
    await document.fonts.ready
    const problems = new Set()
    for (const el of [container, ...container.querySelectorAll('*')]) {
      if (!(el instanceof HTMLElement) || !el.getClientRects().length) continue
      if (!el.matches('input, textarea') &&
          ![...el.childNodes].some(n => n.nodeType === Node.TEXT_NODE && n.data.trim())) continue
      const style = getComputedStyle(el)
      for (const key of ['fontSize', 'lineHeight', 'letterSpacing']) {
        const value = style[key]
        if (value.endsWith('px') && !Number.isInteger(parseFloat(value))) {
          problems.add(`${el.className || el.tagName} ${key} ${value} at ${innerWidth}px`)
        }
      }
    }
    return [...problems]
  })
  assert.deepEqual(issues, [])
}
