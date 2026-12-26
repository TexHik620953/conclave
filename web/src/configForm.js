// Pure config-form helpers shared by ConfigView sections. No Vue imports so
// Node tests can cover parsing/normalization without mounting components.

export function parsePairs(raw, label) {
  const out = {}
  const lines = String(raw || '').split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line || line.startsWith('#')) continue
    const at = line.indexOf('=')
    if (at <= 0) throw new Error(`${label} line ${i + 1}: use KEY=VALUE`)
    const key = line.slice(0, at).trim()
    if (!key) throw new Error(`${label} line ${i + 1}: key is empty`)
    out[key] = line.slice(at + 1).trim()
  }
  return out
}

export function splitCommand(raw) {
  const args = []
  let current = ''
  let quote = ''
  let escaped = false
  for (const ch of String(raw || '').trim()) {
    if (escaped) { current += ch; escaped = false; continue }
    if (ch === '\\' && quote !== "'") { escaped = true; continue }
    if (quote) {
      if (ch === quote) quote = ''
      else current += ch
      continue
    }
    if (ch === '"' || ch === "'") { quote = ch; continue }
    if (/\s/.test(ch)) {
      if (current) { args.push(current); current = '' }
      continue
    }
    current += ch
  }
  if (quote) throw new Error('Command has an unclosed quote.')
  if (escaped) current += '\\'
  if (current) args.push(current)
  return args
}

export function optionalInt(value) {
  if (value === '' || value === null || value === undefined) return undefined
  const n = Number(value)
  return Number.isFinite(n) ? Math.trunc(n) : value
}

export function validDuration(text) {
  const pattern = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g
  let total = 0
  const rest = String(text).replace(pattern, (_, value, unit) => {
    const scale = { ns: 1e-9, us: 1e-6, µs: 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 }[unit]
    total += Number(value) * scale
    return ''
  })
  return rest === '' && total > 0
}

export function profilePayload(form) {
  const profile = JSON.parse(JSON.stringify(form))
  profile.agent ||= { model: '', effort: 'medium' }
  profile.master ||= { model: '', effort: 'high' }
  profile.timeouts ||= {}
  profile.limits ||= { max_parallel: 8, max_iterations: 6 }
  profile.limits.max_parallel = Number(profile.limits.max_parallel)
  profile.limits.max_iterations = Number(profile.limits.max_iterations)
  for (const agent of [profile.agent, profile.master]) {
    const steps = optionalInt(agent.max_steps)
    if (steps === undefined) delete agent.max_steps
    else agent.max_steps = steps
  }
  for (const field of ['first_token', 'idle']) {
    profile.timeouts[field] = String(profile.timeouts[field] || '').trim()
  }
  profile.workers = (profile.workers || []).map(w => {
    const min = Number(w._min || 1)
    const max = Number(w._max || 5)
    const complexity = []
    for (let i = min; i <= max; i++) complexity.push(i)
    delete w._min
    delete w._max
    const steps = optionalInt(w.max_steps)
    if (steps === undefined) delete w.max_steps
    else w.max_steps = steps
    return {
      ...w, effort: w.effort || 'medium', instances: Number(w.instances), complexity,
      retry_model: String(w.retry_model || '').trim(), retry_effort: String(w.retry_effort || '').trim(),
    }
  })
  return profile
}
