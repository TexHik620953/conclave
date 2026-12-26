// Pure chat transcript helpers shared by ChatView/ChatTranscript. Keeping them
// free of Vue imports lets Node tests cover tool summaries and turn grouping.

export function parseToolJson(raw) {
  if (!raw) return null
  try {
    const value = JSON.parse(raw)
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null
  } catch { return null }
}

export function askSummary(raw) {
  const args = parseToolJson(raw) || {}
  const questions = Array.isArray(args.questions) ? args.questions : []
  const text = args.title || questions[0]?.text || args.agent_context || ''
  return questions.length > 1 ? `${questions.length} questions · ${text}` : text
}

export function askQuestions(item) {
  const args = parseToolJson(item.args) || {}
  const answers = parseToolJson(item.content) || {}
  const asked = Array.isArray(args.questions) ? args.questions : []
  const ids = [...new Set([...asked.map(q => q.id).filter(Boolean), ...Object.keys(answers)])]
  return ids.map(id => {
    const question = asked.find(q => q.id === id) || {}
    const answer = answers[id] && typeof answers[id] === 'object' ? answers[id] : {}
    const options = Array.isArray(answer.options) && answer.options.length ? answer.options : (Array.isArray(question.options) ? question.options : [])
    const selected = Array.isArray(answer.selected) ? answer.selected : (Array.isArray(question.selected) ? question.selected : [])
    const custom = answer.custom_text || question.custom_text || ''
    const values = selected.map(optId => options.find(opt => opt.id === optId)?.label || optId)
    if (custom) values.push(custom)
    return { id, text: answer.text || question.text || id, answer: values.filter(Boolean).join(', ') }
  })
}

export function askFailure(raw) {
  const text = String(raw || '').trim()
  if (!text || /context canceled|context cancelled/i.test(text)) return 'Question cancelled'
  return text.replace(/^ERROR:\s*/i, '')
}

export function toolSummary(name, raw) {
  let args = {}
  try { args = JSON.parse(raw || '{}') } catch {}
  if (name === 'ask_user') return askSummary(raw)
  if (name === 'read_file' || name === 'write_file' || name === 'edit_file' || name === 'list_dir') return args.path || ''
  if (name === 'shell' || name === 'shell_background') return args.command || ''
  if (name === 'grep') return [args.pattern, args.path].filter(Boolean).join(' · ')
  if (name === 'glob') return args.pattern || ''
  if (name === 'git') return args.args || ''
  if (args.path) return args.path
  if (args.command) return args.command
  const first = Object.entries(args).find(([, v]) => typeof v === 'string' && v)
  return first ? String(first[1]) : ''
}

export function toolStateLabel(status) {
  if (status === 'running') return 'Running'
  if (status === 'failed') return 'Failed'
  return 'Done'
}

// One visual turn per uninterrupted assistant/tool sequence. A single turn can
// contain reasoning, tool calls and the final answer without repeating avatars.
export function buildTurns(chat) {
  const out = []
  let turn = null
  const flush = () => {
    if (!turn) return
    for (let j = turn.entries.length - 1; j >= 0; j--) {
      const entry = turn.entries[j]
      if (entry.item.kind === 'assistant' && entry.item.content) { turn.answer = entry; break }
    }
  }
  chat.forEach((m, index) => {
    if (m.kind === 'user') {
      flush()
      turn = null
      out.push({ kind: 'user', item: m, index, key: 'user-' + (m.messageIndex ?? index) })
      return
    }
    if (!turn) {
      turn = { kind: 'assistant', entries: [], answer: null, key: 'assistant-' + (m.messageIndex ?? index) }
      out.push(turn)
    }
    turn.entries.push({ item: m, index })
  })
  flush()
  return out
}
