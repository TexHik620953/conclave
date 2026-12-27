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
