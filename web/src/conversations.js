export function modeLabel(mode) {
  return mode === 'conclave' ? 'Team' : 'Chat'
}

export function newLabel(mode) {
  return mode === 'conclave' ? 'New team session' : 'New chat'
}

export function titleOf(session) {
  if (session?.title && session.title !== 'New session') return session.title
  return session?.mode === 'conclave' ? 'Untitled team session' : 'Untitled chat'
}

// Older sessions may have two independent transcripts under one ID.
export function transcripts(s) {
  if (s.has_chat && s.has_team) return [{ ...s, mode: 'build' }, { ...s, mode: 'conclave' }]
  if (s.has_team) return [{ ...s, mode: 'conclave' }]
  if (s.has_chat) return [{ ...s, mode: 'build' }]
  return [s]
}
