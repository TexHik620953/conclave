import { store, toast, armWatchdog, clearWatchdog } from './core.js'

export function modelErrorMessage(text = '') {
  if (/(?:127\.0\.0\.1|localhost|\[::1\]):11434\b/i.test(text) && /connection refused|actively refused|ECONNREFUSED/i.test(text)) {
    return 'Cannot reach Ollama on port 11434. Start Ollama on the Conclave server, then retry.'
  }
  return text
}

function isCancellation(text = '') {
  const t = String(text).toLowerCase()
  return t.includes('context canceled') || t.includes('context cancelled')
}

function streamEntry(agentId) {
  return store.chat.findIndex(e => e.kind === 'assistant' && e.agentId === agentId && e.streaming)
}

// Event reducer receives the workspace resource refreshers explicitly so the
// store facade has no hidden dependency on scheduling internals.
export function createEventHandler({ scheduleStateRefresh, scheduleBoardRefresh, resyncWorkspace }) {
  return function handleEvent(ev) {
    if (ev.seq) {
      if (store.lastEventSeq && ev.seq > store.lastEventSeq + 1) resyncWorkspace('event_gap')
      if (ev.seq > store.lastEventSeq) store.lastEventSeq = ev.seq
    }
    if (['usage.updated', 'workspace.finished', 'task.finished', 'queue.changed', 'board.changed', 'run.phase_changed'].includes(ev.type)) {
      store.usageRevision++
    }
    if (ev.type?.startsWith('question.')) store.questionsRevision++
    if (ev.session_id && ev.session_id !== store.state?.session?.id &&
        /^(assistant\.|tool[s]?\.|agent\.|usage\.updated|session\.error)/.test(ev.type)) return
    if (!ev.agent_id && ev.type?.startsWith('assistant.')) ev.agent_id = 'main'
    store.lastEventAt = Date.now()
    if (store.busy) armWatchdog()
    const chatAgent = !ev.agent_id || ['main', 'master', 'master-review'].includes(ev.agent_id)
    switch (ev.type) {
      case 'assistant.started':
        if (!chatAgent) return
        store.phase = 'thinking…'
        store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true })
        break
      case 'assistant.reasoning':
        if (!chatAgent) return
        store.phase = 'thinking…'
        let ri = streamEntry(ev.agent_id || 'main')
        if (ri < 0) { store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true }); ri = store.chat.length - 1 }
        store.chat[ri].reasoning += ev.text || ''
        break
      case 'assistant.delta':
        if (!chatAgent) return
        store.phase = 'streaming…'
        let si = streamEntry(ev.agent_id || 'main')
        if (si < 0) { store.chat.push({ kind: 'assistant', agentId: ev.agent_id, content: '', reasoning: '', streaming: true }); si = store.chat.length - 1 }
        store.chat[si].content += ev.text || ''
        break
      case 'assistant.completed':
        if (!chatAgent) return
        {
          const p = ev.payload || {}
          const i = streamEntry(ev.agent_id || 'main')
          if (i >= 0) { store.chat[i].content = p.content || store.chat[i].content; store.chat[i].reasoning = p.reasoning || store.chat[i].reasoning; store.chat[i].streaming = false }
        }
        break
      case 'tool.started': {
        if (!chatAgent) return
        const call = ev.payload?.call
        if (!call) return
        store.phase = 'running ' + call.name + '…'
        store.chat.push({ kind: 'tool', id: call.id, name: call.name, args: call.arguments || '', content: '', status: 'running', batchId: ev.payload?.batch_id || '' })
        break
      }
      case 'tools.batch.started':
        if (chatAgent) store.phase = `running ${ev.payload?.calls?.length || 0} tools…`
        break
      case 'tool.running':
        if (chatAgent) store.phase = `running ${ev.payload?.name || 'tool'}… ${ev.payload?.elapsed_seconds || 0}s`
        break
      case 'tool.completed':
      case 'tool.failed': {
        if (!chatAgent) return
        const id = ev.payload?.call_id
        const entry = store.chat.find(e => e.kind === 'tool' && e.id === id)
        if (entry) { entry.content = ev.text || ''; entry.status = ev.type === 'tool.failed' ? 'failed' : 'done' }
        break
      }
      case 'usage.updated': {
        const r = ev.payload
        if (r && r.provider) {
          store.ledger.by_model ??= {}
          const key = r.provider + '/' + r.model
          const m = store.ledger.by_model[key] || { provider: r.provider, model: r.model, input_tokens: 0, output_tokens: 0, requests: 0 }
          m.input_tokens += r.input_tokens || 0; m.output_tokens += r.output_tokens || 0; m.requests += r.requests || 0
          m.last_context = r.last_context || m.last_context; m.context_window = r.context_window || m.context_window
          store.ledger.by_model[key] = m
        }
        break
      }
      case 'agent.started':
        if (ev.agent_id === 'main') { store.busy = true; armWatchdog() }
        if (ev.agent_id === 'master' || ev.agent_id === 'master-review') { store.busy = true; store.phase = 'Coordinator is thinking…'; store.requestStartedAt = Date.now(); armWatchdog() }
        break
      case 'agent.finished':
        if (ev.agent_id === 'master' || ev.agent_id === 'master-review') scheduleStateRefresh({ resetChat: true, immediate: true })
        break
      case 'workspace.finished':
        if (ev.session_id && ev.session_id !== store.state?.session?.id) break
        store.pendingQuestion = null
        if (ev.text && (!isCancellation(ev.text) || ev.text.includes('save response:'))) store.lastError = ev.text
        scheduleStateRefresh({ resetChat: true, immediate: true }).catch(() => { if (store.busy) armWatchdog() })
        break
      case 'agent.error':
        if (ev.agent_id === 'main') break // wait for the saved turn
        if (!ev.agent_id || ['main', 'master', 'master-review'].includes(ev.agent_id)) {
          clearWatchdog(); store.busy = false; store.phase = ''; store.lastError = ev.text || 'agent error'; toast(modelErrorMessage(store.lastError), 'error'); scheduleStateRefresh({ resetChat: true, immediate: true })
        }
        break
      case 'agent.cancelled':
        break
      case 'session.error':
        break // workspace.finished follows after persistence and releases the composer
      case 'run.error':
        if (isCancellation(ev.text)) { clearWatchdog(); store.busy = false; store.phase = ''; break }
        clearWatchdog(); store.busy = false; store.phase = ''; store.lastError = ev.text || 'agent error'; toast(modelErrorMessage(store.lastError), 'error'); scheduleStateRefresh({ resetChat: true, immediate: true })
        break
      case 'queue.changed':
        scheduleStateRefresh()
        if (store.view === 'board') scheduleBoardRefresh()
        break
      case 'board.changed':
      case 'task.finished':
        // The Board and Team panel already display live task state. One
        // operation can publish dozens of intermediate board.changed events.
        if (ev.type === 'task.finished' && store.view !== 'board' && store.state?.session?.mode !== 'conclave') {
          toast(ev.text || 'Task finished')
        }
        if (store.view === 'board') scheduleBoardRefresh()
        scheduleStateRefresh()
        break
      case 'question.created':
        if (!ev.task_id && ev.payload?.id && ev.session_id && ev.session_id === store.state?.session?.id) {
          store.pendingQuestion = ev.payload
        }
        scheduleStateRefresh()
        break
      case 'question.escalated':
        scheduleStateRefresh()
        break
      case 'question.answered':
      case 'question.deleted':
        if (!ev.payload?.id || !store.pendingQuestion || ev.payload.id === store.pendingQuestion.id) store.pendingQuestion = null
        scheduleStateRefresh()
        break
      case 'plan.ready':
        if (store.view !== 'board' && store.view !== 'chat') toast('Team plan is ready for approval')
        if (store.state) scheduleStateRefresh({ resetChat: true, immediate: true })
        break
      case 'run.phase_changed':
        if (store.view === 'board') scheduleBoardRefresh()
        if (ev.payload?.phase === 'paused' || ev.payload?.phase === 'cancelled') store.lastError = ''
        if (store.state) scheduleStateRefresh({ resetChat: !store.busy })
        break
      case 'job.finished':
        toast(ev.text || 'background job finished')
        break
    }
  }
}
