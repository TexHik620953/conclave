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
  let started = false
  const text = String(raw || '').trim()
  for (let i = 0; i < text.length; i++) {
    const ch = text[i]
    // Keep Windows paths intact. Escape only a separator or quote.
    if (ch === '\\' && (!quote && /[\s'"]/.test(text[i + 1]) || quote === '"' && text[i + 1] === '"')) {
      current += text[++i]
      started = true
      continue
    }
    if (quote) {
      if (ch === quote) quote = ''
      else current += ch
      continue
    }
    if (ch === '"' || ch === "'") { quote = ch; started = true; continue }
    if (/\s/.test(ch)) {
      if (started) { args.push(current); current = ''; started = false }
      continue
    }
    current += ch
    started = true
  }
  if (quote) throw new Error('Command has an unclosed quote.')
  if (started) args.push(current)
  return args
}

export function formatCommand(args = []) {
  return args.map(arg => !arg || /[\s'"\\]/.test(arg) ? `'${arg.replaceAll("'", "'\\''")}'` : arg).join(' ')
}

export function workerCapacity(profile, providers) {
  const slots = new Map()
  const limit = Number(profile.limits.max_parallel) || 0
  for (const w of profile.workers) {
    const id = w.model.split('/')[0]
    slots.set(id, (slots.get(id) || 0) + Math.max(1, Number(w.instances) || 1))
  }
  let total = 0, available = 0
  const capped = []
  for (const [id, count] of slots) {
    const cap = providers[id]?.max_parallel || limit
    total += count
    available += Math.min(count, cap)
    if (cap < count && cap < limit) capped.push(`${id}: ${cap}`)
  }
  return { total, limit, concurrent: Math.max(0, Math.min(available, limit)), capped }
}

export function effortLabel(model, value) {
  if (!model?.effort) return 'Not used'
  const sent = model.effort_levels?.[value] ?? value
  return sent === value ? value : `${value} → ${sent || 'default'}`
}

export function modelAssignments(cfg) {
  const assignments = new Map()
  function collect(name, profile, project) {
    function add(model, role, field, worker) {
      if (!model) return
      if (!assignments.has(model)) assignments.set(model, [])
      assignments.get(model).push({ name, project, role, field, worker })
    }
    add(profile.agent.model, 'Chat', 'agent')
    add(profile.master.model || profile.agent.model, 'Coordinator', 'master')
    for (const worker of profile.workers || []) {
      add(worker.model, worker.id, 'model', worker.id)
      add(worker.retry_model, `${worker.id} retry`, 'retry_model', worker.id)
    }
  }
  for (const [name, profile] of Object.entries(cfg.profiles)) {
    collect(name, profile, cfg.workspace_overrides.includes(name))
  }
  for (const [name, profile] of Object.entries(cfg.profile_originals || {})) collect(name, profile, false)
  return assignments
}

export function optionalInt(value) {
  if (value === '' || value === null || value === undefined) return undefined
  const n = Number(value)
  return Number.isInteger(n) ? n : value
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
  if (!profile.team_instructions?.trim()) delete profile.team_instructions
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
    if (!w.responsibility?.trim()) delete w.responsibility
    const steps = optionalInt(w.max_steps)
    if (steps === undefined) delete w.max_steps
    else w.max_steps = steps
    return {
      ...w, effort: w.effort || 'medium', instances: Number(w.instances),
      retry_model: String(w.retry_model || '').trim(), retry_effort: String(w.retry_effort || '').trim(),
    }
  })
  return profile
}
