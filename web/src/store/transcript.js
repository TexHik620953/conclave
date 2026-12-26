import { api, store, runtime, readSignal, queueJob, applyTranscriptPage, inlineTranscript } from './core.js'

export function scheduleTranscriptRefresh(immediate = false) {
  if (!store.workspace) return Promise.resolve()
  const requestToken = ++runtime.transcriptToken
  return queueJob('transcript', async version => {
    const session = store.state?.session
    if (!session) return
    const wsId = store.workspace?.id
    const sessionId = session.id
    const mode = session.mode
    store.transcriptLoading = true
    try {
      const page = await api.transcript(wsId, sessionId, mode, '', { signal: readSignal() })
      if (version !== runtime.workspaceVersion || store.workspace?.id !== wsId || requestToken !== runtime.transcriptToken) return
      if (store.state?.session?.id !== sessionId || store.state?.session?.mode !== mode) return
      store.stale.transcript = false
      applyTranscriptPage(page, false)
    } catch (e) {
      if (version === runtime.workspaceVersion && e?.name !== 'AbortError') store.stale.transcript = true
    } finally {
      if (version === runtime.workspaceVersion && requestToken === runtime.transcriptToken) store.transcriptLoading = false
    }
  }, { immediate, delay: 120 })
}

export function refreshTranscript(immediate = true) {
  return scheduleTranscriptRefresh(immediate)
}

export async function loadOlderTranscript() {
  if (!store.workspace || !store.transcriptHasOlder || store.transcriptNextBefore == null || store.transcriptLoadingOlder || store.transcriptLoading) return false
  const version = runtime.workspaceVersion
  const wsId = store.workspace.id
  const session = store.state?.session
  if (!session) return false
  const before = store.transcriptNextBefore
  store.transcriptLoadingOlder = true
  try {
    const page = await api.transcript(wsId, session.id, session.mode, before, { signal: readSignal() })
    if (version !== runtime.workspaceVersion || store.workspace?.id !== wsId) return false
    if (store.state?.session?.id !== session.id || store.state?.session?.mode !== session.mode) return false
    applyTranscriptPage(page, true)
    store.stale.transcript = false
    return true
  } catch (e) {
    if (version === runtime.workspaceVersion && e?.name !== 'AbortError') store.stale.transcript = true
    return false
  } finally {
    if (version === runtime.workspaceVersion) store.transcriptLoadingOlder = false
  }
}

export async function loadTranscriptIfNeeded(payload) {
  if (!inlineTranscript(payload?.state?.session)) await refreshTranscript(true)
}
