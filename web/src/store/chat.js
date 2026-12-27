import {
  store, runtime, api, toast, chatDrafts, applyPayload, armWatchdog, clearWatchdog,
} from './core.js'
import { loadTranscriptIfNeeded } from './transcript.js'
import { refreshState } from './workspace.js'

export async function sendMessage(text) {
  if (!store.workspace || !text.trim() || store.busy || store.compacting) return false
  runtime.stateVersion++
  store.busy = true
  store.phase = 'waiting for model…'
  store.lastError = ''
  store.requestStartedAt = Date.now()
  store.lastEventAt = Date.now()
  armWatchdog()
  const pending = { kind: 'user', content: text }
  store.chat.push(pending)
  const version = runtime.workspaceVersion
  try { await api.send(store.workspace.id, text, store.state?.session); return true }
  catch (e) {
    if (version !== runtime.workspaceVersion) return false
    const index = store.chat.indexOf(pending)
    if (index >= 0) store.chat.splice(index, 1)
    clearWatchdog(); store.busy = false; store.phase = ''
    toast(e.message, 'error')
    await refreshState(true).catch(() => {})
    return false
  }
}

export async function answerQuestion(id, answers) {
  if (!store.workspace || !id) return false
  try {
    await api.answerQuestions(store.workspace.id, id, answers)
    await refreshState(false).catch(() => {})
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  }
}

export async function cancelRequest() {
  if (!store.workspace || !store.busy || store.phase === 'Stopping…') return
  const version = runtime.workspaceVersion
  const previous = store.phase
  store.phase = 'Stopping…'
  try { await api.cancel(store.workspace.id, store.state.session) }
  catch (e) {
    if (version === runtime.workspaceVersion) {
      if (store.busy) store.phase = previous
      toast(e.message, 'error')
    }
    return
  }
  if (version === runtime.workspaceVersion) await refreshState(false).catch(() => {})
}

export async function continueChat() {
  return resumeTurn(null)
}

export async function regenerate(index = -1) {
  return resumeTurn(index)
}

async function resumeTurn(index) {
  if (!store.workspace || store.busy || store.compacting) return
  const version = runtime.workspaceVersion
  const session = store.state.session
  const previous = store.chat
  runtime.stateVersion++
  if (index !== null && previous.at(-1)?.kind === 'assistant') {
    store.chat = previous.slice(0, -1)
  }
  store.busy = true
  store.phase = index === null ? 'continuing…' : 'waiting for model…'
  store.lastError = ''
  store.requestStartedAt = Date.now()
  armWatchdog()
  try {
    if (index === null) await api.continueChat(store.workspace.id, session)
    else await api.regenerate(store.workspace.id, index, session)
  } catch (e) {
    if (version !== runtime.workspaceVersion || store.state?.session?.id !== session.id) return
    clearWatchdog()
    store.chat = previous
    store.busy = false
    store.phase = ''
    store.lastError = e.message
    await refreshState(true).catch(() => {})
  }
}

export async function revertTo(index, text = '') {
  if (!store.workspace || store.busy || store.compacting) return false
  const version = runtime.workspaceVersion
  try {
    const payload = await api.revert(store.workspace.id, index, store.state.session)
    if (version !== runtime.workspaceVersion) return false
    store.lastError = ''
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
    const session = payload.state?.session
    if (session?.id && text) chatDrafts.set(`${store.workspace.id}:${session.id}:${session.mode}`, text)
    toast('Prompt moved to input')
    return true
  } catch (e) {
    toast(e.message, 'error')
    return false
  }
}
export async function forkAt(index) {
  if (!store.workspace || store.busy || store.compacting || !Number.isInteger(index)) return
  const version = runtime.workspaceVersion
  try {
    const payload = await api.fork(store.workspace.id, index + 1, store.state.session)
    if (version !== runtime.workspaceVersion) return
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
    toast('Conversation forked')
  } catch (e) { toast(e.message, 'error') }
}

async function updateChatSetting(action, value) {
  const version = runtime.workspaceVersion
  const session = store.state?.session
  if (!session || store.busy || store.compacting) return false
  try {
    const payload = await action(store.workspace.id, value, session)
    if (version !== runtime.workspaceVersion || store.state?.session?.id !== session.id || store.state.session.mode !== session.mode) return false
    applyPayload(payload, false)
    return true
  } catch (e) {
    if (version === runtime.workspaceVersion) {
      if (e.status === 409) await refreshState(true).catch(() => {})
      toast(e.message, 'error')
    }
    return false
  }
}
export const switchModel = model => updateChatSetting(api.setModel, model)
export const switchEffort = effort => updateChatSetting(api.setEffort, effort)
export const switchPlanOnly = value => updateChatSetting(api.setPlanOnly, value)
export async function switchProfile(profile) {
  try { applyPayload(await api.setProfile(store.workspace.id, profile), false); toast('profile: ' + profile); return true } catch (e) { toast(e.message, 'error'); return false }
}
export async function newSession(mode = store.state?.session?.mode) {
  const session = store.state?.session
  // An unsent draft already is a new chat: keep its id and input instead of
  // minting another empty session.
  const draft = session && !store.sessions.some(s => s.id === session.id) &&
    !((session.message_count ?? (session.messages?.length || 0) + (session.conclave_messages?.length || 0)) > 0)
  if (draft && session.mode === mode) {
    window.dispatchEvent(new CustomEvent('conclave-focus-composer'))
    return
  }
  const version = runtime.workspaceVersion
  try {
    const payload = await api.newSession(store.workspace.id, mode)
    if (version === runtime.workspaceVersion) {
      applyPayload(payload, true)
      await loadTranscriptIfNeeded(payload)
    }
  } catch (e) { toast(e.message, 'error') }
}
export async function sendToTeam(text) {
  if (store.busy || !text?.trim() || store.state?.session?.mode !== 'build') return
  const version = runtime.workspaceVersion
  const source = store.state.session.id
  try {
    const payload = await api.newSession(store.workspace.id, 'conclave', source)
    if (version !== runtime.workspaceVersion) return
    const key = `${store.workspace.id}:${payload.state.session.id}:conclave`
    chatDrafts.set(key, text)
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
  } catch (e) { toast(e.message, 'error') }
}

export async function openSession(id, mode) {
  try {
    const version = runtime.workspaceVersion
    const payload = await api.openSession(store.workspace.id, id, mode)
    if (version !== runtime.workspaceVersion) return false
    if (payload?.missing) {
      toast('Conversation not found. The current conversation is unchanged.', 'error')
      return false
    }
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
    return true
  } catch (e) {
    // A route can point at a draft that vanished after a server restart.
    if (!/not found/i.test(e.message)) toast(e.message, 'error')
    return false
  }
}
export async function renameSession(id, title) {
  if (!id || !title.trim()) return false
  try {
    applyPayload(await api.renameSession(store.workspace.id, id, title.trim()), false)
    return true
  } catch (e) {
    // A draft chat that was never sent lives only in server memory; falling
    // back to the previous session is expected after a restart.
    if (!/not found/i.test(e.message)) toast(e.message, 'error')
    return false
  }
}
export async function deleteSession(id) {
  if (!id) return false
  try {
    const key = `${store.workspace.id}:${id}`
    const payload = await api.deleteSession(store.workspace.id, id)
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
    for (const mode of ['build', 'conclave']) chatDrafts.delete(`${key}:${mode}`)
    return true
  }
  catch (e) { toast(e.message, 'error'); return false }
}
export async function compactSession() {
  if (!store.workspace || store.busy || store.compacting) return
  const count = store.state?.session?.message_count ?? store.transcriptTotal ?? store.state?.session?.messages?.length ?? 0
  if (count < 4) {
    toast('Compaction becomes available after at least 4 messages', 'error')
    return
  }
  const version = runtime.workspaceVersion
  store.compacting = true
  try {
    const payload = await api.compact(store.workspace.id, store.state.session)
    if (version !== runtime.workspaceVersion) return
    store.lastError = ''
    applyPayload(payload, true)
    await loadTranscriptIfNeeded(payload)
    toast('Context compacted')
  } catch (e) {
    if (version === runtime.workspaceVersion) toast(e.message, 'error')
  } finally {
    if (version === runtime.workspaceVersion) store.compacting = false
  }
}
export async function openLogs() {
  try { store.logs = (await api.logs()).logs || []; store.logsOpen = true } catch (e) { toast(e.message, 'error') }
}
export async function conclaveAction(action) {
  const run = store.conclave?.run
  if (!store.workspace || !run?.id || store.pendingTeamAction) return false
  // Team and Board can initiate the same command. A run change invalidates
  // the token, even if the previous workspace is subsequently reopened.
  store.pendingTeamAction = { action, runId: run.id }
  const pending = store.pendingTeamAction
  try {
    const payload = await api.conclave(store.workspace.id, action, run.id)
    if (store.pendingTeamAction !== pending) return false
    applyPayload(payload, false)
    const label = { approve: 'Plan approved', pause: 'Run paused', resume: 'Run resumed', cancel: 'Run cancelled', retry_review: 'Review restarted', reverify: 'Verification refreshed' }[action] || 'Team action applied'
    toast(label)
    return true
  } catch (e) {
    if (store.pendingTeamAction === pending) toast(e.message, 'error')
    return false
  } finally {
    if (store.pendingTeamAction === pending) store.pendingTeamAction = null
  }
}
