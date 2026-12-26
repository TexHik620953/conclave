<script setup>
import { Bot } from '@lucide/vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '../api'
import { readSignal, store } from '../store'

const agents = ref([])
const lastAttempt = ref(null)
const loading = ref(false)
const loaded = ref(false)
const error = ref('')
const now = ref(Date.now())
let loadTimer = null
let tickTimer = null
let requestVersion = 0
let stopped = true
let failures = 0
let inFlight = null
let pending = false

function pollDelay() {
  return Math.min(2000 * 2 ** Math.min(failures, 4), 30000)
}
function clearPollTimer() {
  if (loadTimer) { clearTimeout(loadTimer); loadTimer = null }
}
function syncPolling(delay = pollDelay()) {
  clearPollTimer()
  if (stopped || document.hidden || !agents.value.length) return
  loadTimer = setTimeout(async () => {
    loadTimer = null
    if (stopped || document.hidden) return
    now.value = Date.now()
    await load()
  }, delay)
}
function onVisibility() {
  if (document.hidden) { clearPollTimer(); return }
  now.value = Date.now()
  load()
}
onMounted(() => {
  stopped = false
  load()
  tickTimer = setInterval(() => { if (!document.hidden) now.value = Date.now() }, 1000)
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  stopped = true
  if (tickTimer) clearInterval(tickTimer)
  clearPollTimer()
  document.removeEventListener('visibilitychange', onVisibility)
})
watch(() => [store.usageRevision, store.resyncRevision], () => { if (!document.hidden) load() })

async function load() {
  if (!store.workspace) return false
  if (inFlight) { pending = true; return inFlight }
  const version = ++requestVersion
  loading.value = true
  inFlight = (async () => {
    let ok = false
    try {
      const data = await api.agents(store.workspace.id, { signal: readSignal() })
      if (version !== requestVersion) return false
      agents.value = data.agents || []
      lastAttempt.value = data.last_attempt || null
      error.value = ''
      store.stale.agents = false
      failures = 0
      now.value = Date.now()
      ok = true
    } catch (e) {
      if (version === requestVersion) {
        failures++
        store.stale.agents = true
        error.value = e.message
      }
    } finally {
      if (version === requestVersion) {
        loading.value = false
        loaded.value = true
      }
    }
    return ok
  })()
  const ok = await inFlight
  inFlight = null
  if (pending) {
    pending = false
    if (!stopped && !document.hidden) load()
  } else if (!stopped && !document.hidden) {
    syncPolling(ok ? 2000 : pollDelay())
  }
  return ok
}

function duration(agent) {
  const start = new Date(agent.started_at).getTime()
  if (!Number.isFinite(start)) return '—'
  const seconds = Math.max(0, Math.round((now.value - start) / 1000))
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  return h ? `${h}h ${m}m` : m ? `${m}m ${s}s` : `${s}s`
}
function tokens(value) {
  value = value || 0
  if (value >= 1_000_000) return (value / 1_000_000).toFixed(1) + 'M'
  if (value >= 1_000) return (value / 1_000).toFixed(1) + 'k'
  return String(value)
}
function contextPct(agent) {
  if (!agent.context_window) return 0
  return Math.min(100, Math.round((agent.last_context || 0) / agent.context_window * 100))
}
function modelName(agent) {
  return agent.model || '—'
}
function providerName(agent) {
  if (agent.provider) return agent.provider
  const model = agent.model || ''
  const at = model.indexOf('/')
  return at > 0 ? model.slice(0, at) : ''
}
function agentTitle(agent) {
  if (agent.kind === 'worker') return agent.worker_id || 'Worker'
  switch (agent.kind) {
    case 'master': return 'Coordinator'
    case 'reviewer': return 'Reviewer'
    case 'chat': return 'Chat agent'
    default: return 'Agent'
  }
}
function agentKind(agent) {
  switch (agent.kind) {
    case 'worker': return 'Worker'
    case 'master': return 'Team'
    case 'reviewer': return 'Review'
    case 'chat': return 'Chat'
    default: return 'Agent'
  }
}
function phaseLabel(agent) {
  const phase = agent.phase || 'running'
  const label = phase.charAt(0).toUpperCase() + phase.slice(1)
  return agent.current_tool ? `${label} · ${agent.current_tool}` : label
}
function openTask(agent) {
  if (!agent.task_id) return
  store.openTaskId = agent.task_id
  store.view = 'board'
}
function openProfile() {
  store.configTab = 'profiles'
  store.view = 'config'
}
function openUsage() { store.view = 'usage' }
function lastAttemptLabel(a) {
  const model = [a.provider, a.model].filter(Boolean).join('/') || 'unknown model'
  return `${model} on ${a.task_id || 'a task'}${a.attempt_id ? ' · ' + a.attempt_id : ''}`
}
const count = computed(() => agents.value.length)
</script>

<template>
  <section class="agents-shell">
    <header class="page-head agents-head">
      <div><h2>Agents</h2><p>Live model agents in this workspace · {{ count }} running</p></div>
      <span :class="['agents-live', { offline: !!error }]"><i></i>{{ error ? 'Reconnecting' : 'Live' }}</span>
    </header>

    <div v-if="error" class="agent-alert" role="alert">
      <span>Couldn’t load agents. {{ error }}</span>
      <button class="btn small" :disabled="loading" @click="load">Retry</button>
    </div>

    <div v-if="!loaded && loading" class="agents-empty">
      <span class="spinner"></span>
      <b>Loading agents…</b>
    </div>

    <template v-else>
      <div v-if="agents.length" class="agent-list">
        <article v-for="agent in agents" :key="agent.id" class="agent-row">
          <div class="agent-main">
            <div class="agent-ident">
              <span class="agent-dot"></span>
              <div class="agent-ident-copy">
                <span class="agent-name-line">
                  <b :title="agentTitle(agent)">{{ agentTitle(agent) }}</b>
                  <em v-if="agent.kind === 'worker'" class="agent-kind">Worker</em>
                </span>
                <small :title="agent.id">{{ agent.id }}</small>
              </div>
            </div>

            <div class="agent-task">
              <span class="agent-label">Task</span>
              <button v-if="agent.task_id" class="agent-link" :title="agent.task_title || agent.task_id" @click="openTask(agent)">{{ agent.task_id }}</button>
              <span v-else class="muted">Workspace chat</span>
              <small v-if="agent.task_title" :title="agent.task_title">{{ agent.task_title }}</small>
            </div>

            <div class="agent-model">
              <span class="agent-label">Model</span>
              <b :title="agent.model">{{ modelName(agent) }}</b>
              <small>{{ providerName(agent) || '—' }}</small>
            </div>

            <div class="agent-context">
              <span class="agent-label">Context</span>
              <span class="ctx-line"><span>{{ tokens(agent.last_context) }} / {{ tokens(agent.context_window) }}</span><em>{{ contextPct(agent) }}%</em></span>
              <span class="ctx-track"><i :style="{ width: contextPct(agent) + '%' }"></i></span>
            </div>

            <div class="agent-tokens">
              <span class="agent-label">Tokens</span>
              <span class="agent-token-pair">
                <b>{{ tokens(agent.input_tokens) }} in</b>
                <b>{{ tokens(agent.output_tokens) }} out</b>
              </span>
              <small v-if="agent.cached_tokens || agent.reasoning_tokens">
                <template v-if="agent.cached_tokens">{{ tokens(agent.cached_tokens) }} cached</template>
                <template v-if="agent.cached_tokens && agent.reasoning_tokens"> · </template>
                <template v-if="agent.reasoning_tokens">{{ tokens(agent.reasoning_tokens) }} reasoning</template>
              </small>
            </div>

            <div class="agent-time">
              <span class="agent-label">Running</span>
              <b>{{ duration(agent) }}</b>
              <small>{{ agent.requests || 0 }} {{ agent.requests === 1 ? 'request' : 'requests' }}</small>
            </div>
          </div>

          <footer class="agent-footer">
            <span :class="['agent-phase', { tool: agent.current_tool }]">{{ phaseLabel(agent) }}</span>
            <div class="agent-actions">
              <button v-if="agent.task_id" class="btn small ghost" @click="openTask(agent)">Open task</button>
              <button class="btn small ghost" @click="openProfile">Profile</button>
            </div>
          </footer>
        </article>
      </div>

      <div v-else-if="!error" class="agents-empty">
        <Bot/>
        <h3>No agents running</h3>
        <p>Agents appear here while a chat response, team run or board task is in progress.</p>
        <div v-if="lastAttempt" class="last-attempt-card">
          <span>Last attempt</span>
          <b>{{ lastAttemptLabel(lastAttempt) }}</b>
          <small>{{ lastAttempt.task_title ? lastAttempt.task_title + ' · ' : '' }}{{ tokens(lastAttempt.input_tokens) }} in · {{ tokens(lastAttempt.output_tokens) }} out · {{ lastAttempt.requests || 0 }} {{ lastAttempt.requests === 1 ? 'request' : 'requests' }}<template v-if="lastAttempt.duration_ms"> · {{ Math.round(lastAttempt.duration_ms / 1000) }}s</template></small>
          <div class="agents-empty-actions">
            <button v-if="lastAttempt.task_id" class="btn" @click="openTask(lastAttempt)">Open last task</button>
            <button class="btn ghost" @click="openUsage">Usage by run</button>
          </div>
        </div>
        <div v-else class="agents-empty-actions">
          <button class="btn" @click="store.view = 'board'">Open board</button>
          <button class="btn ghost" @click="openProfile">Profiles</button>
        </div>
      </div>
    </template>
  </section>
</template>
