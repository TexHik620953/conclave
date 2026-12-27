<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChartNoAxesColumn, ChevronRight } from '@lucide/vue'
import { api } from '../api'
import { readSignal, store } from '../store'

const tab = computed({ get: () => store.usageGroup, set: value => { store.usageGroup = value } })
const loading = ref(false)
const error = ref('')
const models = ref([])
const sessions = ref([])
const runs = ref([])
const titles = ref({})
const expanded = ref({})
let requestVersion = 0
let inFlight = false
let refreshTimer = null
let pendingReload = false

const totals = computed(() => {
  const list = tab.value === 'models' ? models.value : tab.value === 'runs' ? runs.value : sessions.value
  const total = list.reduce((acc, row) => {
    acc.input += row.input_tokens || 0
    acc.output += row.output_tokens || 0
    acc.cached += row.cached_tokens || 0
    acc.reasoning += row.reasoning_tokens || 0
    acc.requests += row.requests || 0
    return acc
  }, { input: 0, output: 0, cached: 0, reasoning: 0, requests: 0 })
  total.avg = total.requests ? Math.round((total.input + total.output) / total.requests) : 0
  return total
})
const countLabel = computed(() => tab.value === 'models' ? 'Models' : tab.value === 'runs' ? 'Runs' : 'Sessions')
const countValue = computed(() => tab.value === 'models' ? models.value.length : tab.value === 'runs' ? runs.value.length : sessions.value.length)
function fmtDuration(ms) {
  if (!ms) return '—'
  const seconds = ms / 1000
  if (seconds < 60) return `${Math.round(seconds)}s`
  const minutes = Math.floor(seconds / 60)
  const rest = Math.round(seconds % 60)
  if (minutes < 60) return rest ? `${minutes}m ${rest}s` : `${minutes}m`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ${minutes % 60}m`
}
function runLabel(run) {
  return run.run_id ? (run.run_id.startsWith('board_') ? 'Board task ' + run.run_id.slice(6) : run.run_id) : 'Run'
}
function modelList(run) {
  return (run.models || []).map(m => `${m.provider}/${m.model}${m.requests ? ` · ${m.requests}` : ''}`).join(', ')
}
function taskLabel(task) { return task.task_id === 'coordinator' ? 'Coordinator & review' : task.task_id }

function scheduleRefresh() {
  clearTimeout(refreshTimer)
  if (document.hidden) return
  refreshTimer = setTimeout(() => { if (!document.hidden) load(true) }, 300)
}
function onVisibilityChange() {
  if (!document.hidden) load(true)
}
onMounted(() => {
  load()
  document.addEventListener('visibilitychange', onVisibilityChange)
})
onBeforeUnmount(() => {
  requestVersion++
  clearTimeout(refreshTimer)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
watch(tab, () => load())
watch(() => store.usageRevision, scheduleRefresh)
watch(() => store.resyncRevision, scheduleRefresh)

async function load(silent = false) {
  if (!store.workspace) return
  if (inFlight && silent) {
    pendingReload = true
    return
  }
  inFlight = true
  const version = ++requestVersion
  const group = tab.value
  if (!silent) {
    loading.value = true
    error.value = ''
  }
  try {
    const data = await api.usage(store.workspace.id, group, { signal: readSignal() })
    if (version !== requestVersion) return
    if (group === 'models') models.value = data.models || []
    else if (group === 'runs') runs.value = data.runs || []
    else {
      sessions.value = data.sessions || []
      titles.value = data.titles || {}
    }
    store.stale.usage = false
    error.value = ''
  } catch (e) {
    if (version !== requestVersion || e?.name === 'AbortError') return
    store.stale.usage = true
    if (!silent) error.value = e.message
  } finally {
    if (version === requestVersion) {
      inFlight = false
      if (!silent) loading.value = false
      if (pendingReload) {
        pendingReload = false
        scheduleRefresh()
      }
    }
  }
}
function fmt(n) {
  n = n || 0
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M'
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k'
  return String(n)
}
function sessionKey(session) { return session.session_id || 'queue' }
function sessionTitle(id) { return titles.value[id] || (id || 'Queue / unassigned') }
function sessionSubtitle(session) {
  if (!session.session_id) return 'Tasks not linked to a session'
  const parts = []
  if (!titles.value[session.session_id]) parts.push(session.session_id)
  if (session.last_used_at) parts.push(when(session.last_used_at))
  if (session.task_ids?.length) parts.push(`${session.task_ids.length} ${session.task_ids.length === 1 ? 'task' : 'tasks'}`)
  return parts.join(' · ')
}
function when(value) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  const seconds = Math.max(0, Math.round((Date.now() - date.getTime()) / 1000))
  if (seconds < 60) return 'just now'
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.round(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.round(hours / 24)
  if (days < 7) return `${days}d ago`
  return date.toLocaleDateString()
}
function toggle(id) { expanded.value[id] = !expanded.value[id] }
</script>

<template>
  <section class="usage-shell">
    <header class="page-head">
      <div><h2>Usage</h2><p>Tokens and requests in this workspace</p></div>
      <div class="tabs" role="tablist" aria-label="Usage grouping">
        <button role="tab" :aria-selected="tab === 'models'" :class="{ active: tab === 'models' }" @click="tab = 'models'">By model</button>
        <button role="tab" :aria-selected="tab === 'sessions'" :class="{ active: tab === 'sessions' }" @click="tab = 'sessions'">By session</button>
        <button role="tab" :aria-selected="tab === 'runs'" :class="{ active: tab === 'runs' }" @click="tab = 'runs'">By run</button>
      </div>
    </header>

    <div class="usage-totals" :aria-busy="loading">
      <div><span>Input</span><b>{{ fmt(totals.input) }}</b><small>{{ totals.cached ? fmt(totals.cached) + ' cached' : 'No cached tokens' }}</small></div>
      <div><span>Output</span><b>{{ fmt(totals.output) }}</b><small>{{ totals.reasoning ? fmt(totals.reasoning) + ' reasoning' : 'No reasoning tokens' }}</small></div>
      <div><span>Requests</span><b>{{ totals.requests }}</b><small>{{ totals.avg ? fmt(totals.avg) + ' tokens / request' : 'No requests yet' }}</small></div>
      <div><span>{{ countLabel }}</span><b>{{ countValue }}</b><small>{{ tab === 'models' ? 'models with usage' : tab === 'runs' ? 'runs with metrics' : 'sessions with usage' }}</small></div>
    </div>

    <div v-if="error" class="usage-alert" role="alert">
      <span>Couldn’t load usage. {{ error }}</span>
      <button class="btn small" :disabled="loading" @click="load()">Retry</button>
    </div>

    <div v-if="tab === 'models' && !(error && !models.length)" class="usage-table">
      <div class="usage-row head">
        <span>Provider / model</span><span>Input</span><span>Output</span><span>Requests</span><span>Sessions</span>
      </div>
      <div v-for="r in models" :key="r.provider + '/' + r.model" class="usage-row">
        <span class="model-cell"><b :title="r.model">{{ r.model }}</b><small>{{ r.provider }}</small></span>
        <span class="usage-num" data-label="Input"><b>{{ fmt(r.input_tokens) }}</b><small v-if="r.cached_tokens">{{ fmt(r.cached_tokens) }} cached</small></span>
        <span class="usage-num" data-label="Output"><b>{{ fmt(r.output_tokens) }}</b><small v-if="r.reasoning_tokens">{{ fmt(r.reasoning_tokens) }} reasoning</small></span>
        <span class="usage-num" data-label="Requests"><b>{{ r.requests || 0 }}</b></span>
        <span class="usage-num" data-label="Sessions"><b>{{ r.sessions || 0 }}</b><small v-if="r.tasks">{{ r.tasks }} {{ r.tasks === 1 ? 'task' : 'tasks' }}</small></span>
      </div>
      <div v-if="loading && !models.length" class="usage-empty"><span class="spinner"></span><b>Loading usage…</b></div>
      <div v-else-if="!models.length && !error" class="usage-empty">
        <ChartNoAxesColumn/>
        <b>No usage recorded yet</b>
        <span>Token usage appears here after the first Chat or Team request in this workspace.</span>
      </div>
    </div>

    <div v-else-if="tab === 'sessions' && !(error && !sessions.length)" class="session-usage-list">
      <article v-for="s in sessions" :key="sessionKey(s)" class="session-usage-card" :class="{ open: expanded[sessionKey(s)] }">
        <button class="session-usage-head" :aria-expanded="!!expanded[sessionKey(s)]" @click="toggle(sessionKey(s))">
          <span class="session-chevron"><ChevronRight/></span>
          <span class="session-name"><b :title="sessionTitle(s.session_id)">{{ sessionTitle(s.session_id) }}</b><small>{{ sessionSubtitle(s) }}</small></span>
          <span class="session-num"><b>{{ fmt(s.input_tokens) }}</b><small>input</small></span>
          <span class="session-num"><b>{{ fmt(s.output_tokens) }}</b><small>output</small></span>
          <span class="session-num"><b>{{ s.requests }}</b><small>requests</small></span>
        </button>
        <div v-if="expanded[sessionKey(s)]" class="session-usage-body">
          <div class="session-model-row head"><span>Model</span><span>Input</span><span>Output</span><span>Requests</span></div>
          <div v-for="m in s.models" :key="m.provider + '/' + m.model" class="session-model-row">
            <span class="model-cell"><b :title="m.model">{{ m.model }}</b><small>{{ m.provider }}</small></span>
            <span class="usage-num" data-label="Input"><b>{{ fmt(m.input_tokens) }}</b><small v-if="m.cached_tokens">{{ fmt(m.cached_tokens) }} cached</small></span>
            <span class="usage-num" data-label="Output"><b>{{ fmt(m.output_tokens) }}</b><small v-if="m.reasoning_tokens">{{ fmt(m.reasoning_tokens) }} reasoning</small></span>
            <span class="usage-num" data-label="Requests"><b>{{ m.requests }}</b></span>
          </div>
          <div v-if="s.task_ids?.length" class="session-tasks"><span>Tasks</span><b v-for="id in s.task_ids" :key="id">{{ id }}</b></div>
        </div>
      </article>
      <div v-if="loading && !sessions.length" class="usage-empty"><span class="spinner"></span><b>Loading usage…</b></div>
      <div v-else-if="!sessions.length && !error" class="usage-empty">
        <ChartNoAxesColumn/>
        <b>No usage recorded yet</b>
        <span>Token usage appears here after the first Chat or Team request in this workspace.</span>
      </div>
    </div>

    <div v-else-if="tab === 'runs' && !(error && !runs.length)" class="run-usage-list">
      <article v-for="run in runs" :key="run.run_id" class="run-usage-card" :class="{ open: expanded['run:' + run.run_id] }">
        <button class="run-usage-head" :aria-expanded="!!expanded['run:' + run.run_id]" @click="toggle('run:' + run.run_id)">
          <span class="session-chevron"><ChevronRight/></span>
          <span class="session-name">
            <b :title="run.run_id">{{ runLabel(run) }}</b>
            <small>{{ run.phase || 'unknown phase' }} · {{ run.tasks?.length || 0 }} {{ run.tasks?.length === 1 ? 'task' : 'tasks' }}<template v-if="run.retries"> · {{ run.retries }} {{ run.retries === 1 ? 'retry' : 'retries' }}</template></small>
          </span>
          <span class="run-num"><b>{{ fmtDuration(run.calendar_ms) }}</b><small>calendar</small></span>
          <span class="run-num"><b>{{ fmtDuration(run.union_active_ms) }}</b><small>active union</small></span>
          <span class="run-num"><b>{{ fmt(run.input_tokens) }}</b><small>input</small></span>
          <span class="run-num"><b>{{ run.requests }}</b><small>requests</small></span>
        </button>
        <div v-if="expanded['run:' + run.run_id]" class="run-usage-body">
          <div class="run-time-grid">
            <span><small>Calendar</small><b>{{ fmtDuration(run.calendar_ms) }}</b></span>
            <span><small>Worker sum</small><b>{{ fmtDuration(run.worker_ms) }}</b></span>
            <span><small>Active union</small><b>{{ fmtDuration(run.union_active_ms) }}</b></span>
            <span><small>Waiting</small><b>{{ fmtDuration(run.wait_ms) }}</b></span>
            <span><small>Paused</small><b>{{ fmtDuration(run.paused_ms) }}</b></span>
            <span :class="{ warn: run.unclassified_percent > 20 }"><small>Unclassified</small><b>{{ run.unclassified_percent || 0 }}%</b></span>
          </div>
          <p v-if="run.models?.length" class="run-models-line"><b>Models:</b> {{ modelList(run) }}</p>
          <div v-for="task in run.tasks || []" :key="task.task_id" class="run-task">
            <header>
              <b>{{ taskLabel(task) }}</b>
              <span v-if="task.title && task.task_id !== 'coordinator'">{{ task.title }}</span>
              <em v-if="task.status">{{ task.status.replaceAll('_', ' ') }}</em>
              <em v-if="task.verify_status">checks {{ task.verify_status }}</em>
            </header>
            <div v-for="attempt in task.attempts || []" :key="attempt.attempt_id" class="run-attempt">
              <div class="run-attempt-main">
                <b>{{ attempt.attempt_no ? 'Attempt ' + attempt.attempt_no : (attempt.agent_id || 'Attempt') }}</b>
                <code v-if="attempt.model">{{ attempt.model }}</code>
                <span v-if="attempt.effort">{{ attempt.effort }}</span>
                <em :class="attempt.outcome || attempt.status">{{ (attempt.outcome || attempt.status || 'unknown').replaceAll('_', ' ') }}</em>
                <span v-if="attempt.retry_reason" class="retry-reason">retry: {{ attempt.retry_reason.replaceAll('_', ' ') }}</span>
              </div>
              <div class="run-attempt-meta">
                <span>work <b>{{ fmtDuration(attempt.duration_ms) }}</b></span>
                <span>wait <b>{{ fmtDuration(attempt.wait_ms) }}</b></span>
                <span><b>{{ attempt.requests }}</b> req</span>
                <span><b>{{ fmt(attempt.input_tokens) }}</b> in</span>
                <span><b>{{ fmt(attempt.output_tokens) }}</b> out</span>
                <span v-if="attempt.cached_tokens"><b>{{ fmt(attempt.cached_tokens) }}</b> cached</span>
                <span v-if="attempt.reasoning_tokens"><b>{{ fmt(attempt.reasoning_tokens) }}</b> reasoning</span>
              </div>
            </div>
            <div v-if="!(task.attempts || []).length" class="run-attempt empty">No attempts recorded for this task.</div>
          </div>
        </div>
      </article>
      <div v-if="loading && !runs.length" class="usage-empty"><span class="spinner"></span><b>Loading runs…</b></div>
      <div v-else-if="!runs.length && !error" class="usage-empty">
        <ChartNoAxesColumn/>
        <b>No run metrics yet</b>
        <span>Run, task and attempt timings appear after a Team or board run records model requests.</span>
      </div>
    </div>
  </section>
</template>
