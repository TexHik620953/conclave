// Pure task-log helpers shared by the Board detail log viewer. No Vue imports
// so Node tests can cover grouping and language detection.

export function splitTool(content) {
  const text = content || ''
  const idx = text.indexOf(' ')
  if (idx < 0) return { name: text || 'tool', args: '' }
  return { name: text.slice(0, idx), args: text.slice(idx + 1) }
}

export function detectLanguage(name, args, content) {
  if (name === 'shell') return 'bash'
  if ((content || '').includes('diff --git') || (content || '').trimStart().startsWith('@@')) return 'diff'
  const m = (args || '').match(/"path"\s*:\s*"([^"]+)"/)
  if (m) {
    const ext = m[1].split('.').pop().toLowerCase()
    const map = { go: 'go', ts: 'typescript', tsx: 'typescript', js: 'javascript', jsx: 'javascript', rs: 'rust', py: 'python', json: 'json', md: 'markdown', yaml: 'yaml', yml: 'yaml', sh: 'bash', sql: 'sql', css: 'css', html: 'xml' }
    if (map[ext]) return map[ext]
  }
  const t = (content || '').trimStart()
  if (t.startsWith('{') || t.startsWith('[')) return 'json'
  return ''
}

export function groupLogs(logs = []) {
  const out = []
  for (let i = 0; i < logs.length; i++) {
    const l = logs[i]
    if (l.kind === 'tool_call') {
      const t = splitTool(l.content)
      const next = logs[i + 1]
      let result = null
      if (next && (next.kind === 'tool_result' || next.level === 'error')) {
        result = next
        i++
      }
      out.push({ type: 'tool', call: l, name: t.name, args: t.args, result, lang: detectLanguage(t.name, t.args, result?.content) })
    } else {
      out.push({ type: 'single', log: l })
    }
  }
  return out
}
