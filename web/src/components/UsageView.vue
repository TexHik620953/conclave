<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChartNoAxesColumn, ChevronRight, Download, Search, X } from '@lucide/vue'
import { api } from '../api'
import { readSignal, store, openSession } from '../store'
import AppSelect from './AppSelect.vue'

const tab = computed({ get: () => store.usageGroup, set: value => { store.usageGroup = value } })
const loading = ref(false)
const error = ref('')
const models = ref([])
const sessions = ref([])
const runs = ref([])
const titles = ref({})
const expanded = ref({})
const periods = [
  { value: '', label: 'All time' }, { value: '1', label: 'Last 24 hours' },
  { value: '7', label: 'Last 7 days' }, { value: '30', label: 'Last 30 days' },
]
const sort = ref('tokens')
const query = ref('')
const selectedModel = ref(null)
const sortOptions = computed(() => [
  { value: 'tokens', label: 'Most tokens' },
  { value: 'requests', label: 'Most requests' },
  ...(tab.value === 'models' ? [] : [{ value: 'recent', label: 'Most recent' }]),
  ...(tab.value === 'runs' ? [{ value: 'calendar_ms', label: 'Longest runs' }] : []),
])
const tokens = row => (row.input_tokens || 0) + (row.output_tokens || 0)
const rows = computed(() => tab.value === 'models' ? models.value : tab.value === 'runs' ? runs.value : sessions.value)
function rank(row) {
  if (sort.value === 'recent') return Date.parse(row.started_at || row.last_used_at) || 0
  return sort.value === 'tokens' ? tokens(row) : row[sort.value] || 0
}
const visible = computed(() => {
  const q = query.value.trim().toLowerCase()
  return rows.value.filter(r => {
    if (!q) return true
    if (selectedModel.value && tab.value === 'sessions') {
      return r.models?.some(m => m.provider === selectedModel.value.provider && m.model === selectedModel.value.model)
    }
    return [r.model && `${r.provider}/${r.model}`, r.session_id, titles.value[r.session_id],
      r.run_id, r.phase, ...(r.task_ids || []), ...(Array.isArray(r.tasks) ? r.tasks.map(t => [t.task_id, t.title].join(' ')) : []),
      ...(r.models || []).map(m => `${m.provider}/${m.model}`)].join(' ').toLowerCase().includes(q)
  })
    .sort((a,b) => rank(b) - rank(a))
})
function percent(n, total) {
  if (!total || !n) return '0%'
  return n / total < 0.001 ? '<0.1%' : `${Math.round(n / total * 1000) / 10}%`
}
function openTask(id) {
  store.view = 'board'
  store.openTaskId = id
}
async function openConversation(id) {
  if (await openSession(id, '')) store.view = 'chat'
}
function findSessions(row) {
  tab.value = 'sessions'
  selectedModel.value = row
  query.value = `${row.provider}/${row.model}`
}
watch(tab, value => {
  if (value !== 'sessions') {
    selectedModel.value = null
    query.value = ''
  }
})
const number = new Intl.NumberFormat()
const exact = n => number.format(n || 0)
const detail = r => `${exact(tokens(r))} tokens · ${exact(r.input_tokens)} input · ${exact(r.output_tokens)} output`
let requestVersion = 0
let inFlight = false
let refreshTimer = null
let pendingReload = false

const totals = computed(() => {
  const total = rows.value.reduce((acc, row) => {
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
const totalTokens = computed(() => totals.value.input + totals.value.output)
function fmtDuration(ms) {
  if (!ms) return '—'
  if (ms < 1000) return `${ms}ms`
  const seconds = Math.round(ms / 1000)
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  if (minutes < 60) return rest ? `${minutes}m ${rest}s` : `${minutes}m`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ${minutes % 60}m`
}
function runLabel(run) {
  const task = run.tasks?.find(t => t.title && t.task_id !== 'coordinator')
  if (run.run_id.startsWith('board_')) return task ? `${task.task_id} · ${task.title}` : 'Board task ' + run.run_id.slice(6)
  return titles.value[run.session_id] || task?.title || 'Team run'
}
function startTime(run) {
  return run.started_at && !run.started_at.startsWith('0001') ? new Date(run.started_at).toLocaleString() : 'No start recorded'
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
watch([tab, () => store.usageDays], () => {
  models.value = sessions.value = runs.value = []
  sort.value = 'tokens'
  expanded.value = {}
  load()
})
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
    const data = await api.usage(store.workspace.id, group, { days: store.usageDays, signal: readSignal() })
    if (version !== requestVersion) return
    if (group === 'models') models.value = data.models || []
    else {
      if (group === 'runs') runs.value = data.runs || []
      else sessions.value = data.sessions || []
      titles.value = data.titles || {}
    }
    store.stale.usage = false
    error.value = ''
  } catch (e) {
    if (version !== requestVersion || e?.name === 'AbortError') return
    store.stale.usage = true
    error.value = e.message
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
function sessionTitle(id) { return titles.value[id] || (id ? 'Untitled session' : 'Queue / unassigned') }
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
    <header class="usage-heading">
      <div><h2>{{ tab === 'runs' ? 'Run totals' : 'Project totals' }}</h2>
        <p>{{ tab === 'runs' ? 'Usage for runs started in this period. Standalone requests are excluded.' : 'All recorded requests in this project for the selected period.' }}</p>
      </div>
      <AppSelect v-model="store.usageDays" :options="periods" aria-label="Usage period"/>
    </header>

    <div v-if="rows.length" class="usage-totals">
      <div><span>Total tokens</span><b>{{ exact(totalTokens) }}</b><small>Input + output</small></div>
      <div><span>Input</span><b>{{ exact(totals.input) }}</b><small>{{ exact(totals.cached) }} cached · {{ percent(totals.cached, totals.input) }}</small></div>
      <div><span>Output</span><b>{{ exact(totals.output) }}</b><small>{{ exact(totals.reasoning) }} reasoning</small></div>
      <div><span>Requests</span><b>{{ exact(totals.requests) }}</b><small>{{ exact(totals.avg) }} tokens / request</small></div>
    </div>
    <div class="breakdown">
      <div class="tabs" role="tablist" aria-label="Usage grouping">
        <button v-for="[key, label] in [['models', 'By model'], ['sessions', 'By session'], ['runs', 'By run']]" :key="key"
          role="tab" :aria-selected="tab === key" :class="{ active: tab === key }" @click="query = ''; tab = key">{{ label }}</button>
      </div>
      <template v-if="rows.length">
        <div class="usage-search">
          <Search/>
          <input v-model="query" type="text" :aria-label="`Search ${tab}`" placeholder="Search" @input="selectedModel = null" @keydown.esc="query = ''"/>
          <button v-if="query" aria-label="Clear usage search" @click="query = ''"><X/></button>
        </div>
        <AppSelect v-model="sort" :options="sortOptions" aria-label="Sort usage"/>
      </template>
    </div>

    <div v-if="error" class="usage-alert" role="alert">
      <span>Couldn’t load usage. {{ error }}</span>
      <button class="btn small" :disabled="loading" @click="load()">Retry</button>
    </div>

    <div v-if="loading && !rows.length" class="usage-empty" role="status">Loading usage…</div>
    <div v-else-if="!rows.length && !error" class="usage-empty">
      <ChartNoAxesColumn/>
      <b>{{ store.usageDays ? 'No data in this period' : tab === 'runs' ? 'No runs yet' : 'No usage recorded yet' }}</b>
      <button v-if="store.usageDays" class="btn" @click="store.usageDays = ''">Show all time</button>
      <span v-else>{{ tab === 'runs' ? 'Team and Board runs appear here.' : 'Send a message in Chat or Team to record usage.' }}</span>
    </div>
    <div v-if="rows.length && query.trim()" class="matches" role="status">
      Showing {{ visible.length }} of {{ rows.length }} {{ tab }}. Totals include all {{ tab }} in this period.
      <button class="link-btn" @click="query = ''">Clear search</button>
    </div>
    <div v-if="tab === 'models' && visible.length" class="usage-table">
      <div class="usage-row head">
        <span>Model</span><span>Token share</span><span>Input</span><span>Output</span><span>Requests</span><span>Sessions</span>
      </div>
      <div v-for="r in visible" :key="r.provider + '/' + r.model" class="usage-row" :title="detail(r)">
        <span class="model-cell"><b :title="r.model">{{ r.model }}</b><small>{{ r.provider }}</small></span>
        <span class="usage-num share" data-label="Token share">
          <b>{{ percent(tokens(r), totalTokens) }}</b>
          <progress :max="totalTokens || 1" :value="tokens(r)" aria-label="Share of tokens"/>
        </span>
        <span class="usage-num" data-label="Input"><b>{{ fmt(r.input_tokens) }}</b><small v-if="r.cached_tokens">{{ fmt(r.cached_tokens) }} cached</small></span>
        <span class="usage-num" data-label="Output"><b>{{ fmt(r.output_tokens) }}</b><small v-if="r.reasoning_tokens">{{ fmt(r.reasoning_tokens) }} reasoning</small></span>
        <span class="usage-num" data-label="Requests"><b>{{ r.requests || 0 }}</b></span>
        <span class="usage-num" data-label="Sessions">
          <button class="link-btn" :aria-label="`Find sessions using ${r.model}`" @click="findSessions(r)">{{ r.sessions ? `${r.sessions} ${r.sessions === 1 ? 'session' : 'sessions'}` : 'Queue only' }}</button>
          <small v-if="r.tasks">{{ r.tasks }} {{ r.tasks === 1 ? 'task' : 'tasks' }}</small>
        </span>
      </div>
    </div>

    <div v-else-if="tab === 'sessions'" class="session-usage-list">
      <article v-for="s in visible" :key="sessionKey(s)" class="session-usage-card" :class="{ open: expanded[sessionKey(s)] }">
        <button class="session-usage-head" :aria-expanded="!!expanded[sessionKey(s)]" @click="toggle(sessionKey(s))">
          <span class="session-chevron"><ChevronRight/></span>
          <span class="session-name"><b :title="sessionTitle(s.session_id)">{{ sessionTitle(s.session_id) }}</b><small>{{ percent(tokens(s), totalTokens) }} of tokens · {{ sessionSubtitle(s) }}</small></span>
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
          <div class="session-tasks">
            <button v-if="titles[s.session_id]" class="link-btn" :disabled="store.busy" @click="openConversation(s.session_id)">Open conversation</button>
            <span v-if="s.task_ids?.length">Tasks</span>
            <button v-for="id in s.task_ids" :key="id" class="link-btn" @click="openTask(id)">{{ id }}</button>
          </div>
        </div>
      </article>
    </div>

    <div v-else-if="tab === 'runs'" class="run-usage-list">
      <article v-for="run in visible" :key="run.run_id" class="run-usage-card" :class="{ open: expanded['run:' + run.run_id] }">
        <button class="run-usage-head" :aria-expanded="!!expanded['run:' + run.run_id]" @click="toggle('run:' + run.run_id)">
          <span class="session-chevron"><ChevronRight/></span>
          <span class="session-name">
            <b :title="run.run_id">{{ runLabel(run) }}</b>
            <small>{{ run.phase?.replaceAll('_', ' ') || 'Unknown phase' }} · {{ startTime(run) }}<template v-if="run.retries"> · {{ run.retries }} {{ run.retries === 1 ? 'retry' : 'retries' }}</template></small>
          </span>
          <span class="run-num"><b>{{ fmtDuration(run.calendar_ms) }}</b><small>elapsed</small></span>
          <span class="run-num" :title="detail(run)"><b>{{ fmt(tokens(run)) }}</b><small>tokens</small></span>
          <span class="run-num"><b>{{ percent(tokens(run), totalTokens) }}</b><small>token share</small></span>
          <span class="run-num"><b>{{ run.requests }}</b><small>requests</small></span>
        </button>
        <div v-if="expanded['run:' + run.run_id]" class="run-usage-body">
          <div class="run-reference"><code>{{ run.run_id }}</code>
            <button v-if="titles[run.session_id]" class="link-btn" :disabled="store.busy" @click="openConversation(run.session_id)">Open conversation</button>
          </div>
          <div class="run-time-grid">
            <span><small>Elapsed</small><b>{{ fmtDuration(run.calendar_ms) }}</b></span>
            <span><small>Worker time</small><b>{{ fmtDuration(run.worker_ms) }}</b></span>
            <span><small>Active time</small><b>{{ fmtDuration(run.union_active_ms) }}</b></span>
            <span><small>Waiting</small><b>{{ fmtDuration(run.wait_ms) }}</b></span>
            <span><small>Paused</small><b>{{ fmtDuration(run.paused_ms) }}</b></span>
            <span :class="{ warn: run.unclassified_percent > 20 }"><small>Unclassified</small><b>{{ run.unclassified_percent || 0 }}%</b></span>
          </div>
          <p class="run-models-line">Worker time adds parallel attempts. Active time counts overlaps once. Unclassified time has no recorded activity.</p>
          <div v-for="m in run.models" :key="m.provider + '/' + m.model" class="run-models-line">
            <b>{{ m.provider }}/{{ m.model }}</b> · {{ exact(tokens(m)) }} tokens · {{ m.requests }} requests
          </div>
          <div v-for="task in run.tasks || []" :key="task.task_id" class="run-task">
            <header>
              <button v-if="task.task_id !== 'coordinator' && task.title" class="link-btn" @click="openTask(task.task_id)">{{ task.task_id }}</button>
              <b v-else>{{ taskLabel(task) }}</b>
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
      <a v-if="rows.length" class="export" :href="`/api/usage/export?id=${encodeURIComponent(store.workspace.id)}`" download><Download/>Export all runs · anonymized JSON</a>
    </div>
  </section>
</template>

<style scoped>
.usage-heading, .breakdown, .run-reference, .matches, .export, .usage-search { display: flex; align-items: center; gap: 12px; }
.usage-heading, .run-reference { justify-content: space-between; }
.usage-heading { margin-bottom: 20px; }
.usage-heading h2 { font: var(--heading); letter-spacing: -1px; }
.usage-heading p, .matches, .run-reference, .export { color: var(--muted); font: var(--caption); margin-top: 4px; }
.usage-heading .app-select, .breakdown .app-select { width: 156px; flex: none; }
.usage-totals { border-block: 1px solid var(--border-soft); background: var(--bg-2); gap: 0; }
.usage-totals > div { background: transparent; border: 0; border-radius: 0; gap: 4px; }
.usage-totals > div:first-child b { color: var(--accent); }
.usage-totals b { overflow-wrap: anywhere; }
.breakdown { gap: 8px; margin-bottom: 16px; }
.breakdown .tabs { margin-right: auto; }
.usage-search { padding: 0 10px; height: var(--control); width: min(28%, 280px); gap: 8px; background: var(--bg-2); border: 1px solid var(--border); border-radius: var(--radius-control); color: var(--dim); }
.usage-search:focus-within { border-color: var(--accent); }
.usage-search input { font: var(--label); color: var(--text); background: transparent; border: 0; outline: 0; width: 100%; min-width: 0; }
.usage-search button { display: grid; place-items: center; }
.matches, .run-reference { flex-wrap: wrap; overflow-wrap: anywhere; }
.matches { margin-bottom: 16px; }
.share progress { appearance: none; width: 100%; height: 6px; border: 0; border-radius: 4px; overflow: hidden; background: var(--border); accent-color: var(--accent); }
.share progress::-webkit-progress-bar { background: var(--border); }
.share progress::-webkit-progress-value { background: var(--accent); border-radius: 4px; }
.usage-num, .run-num, .session-num { overflow-wrap: anywhere; }
.usage-shell .link-btn { font: var(--label); color: var(--accent); text-align: inherit; }
.usage-shell .link-btn:hover, .export:hover { text-decoration: underline; }
.session-tasks { gap: 16px; }
.export { align-self: flex-start; text-decoration: none; padding: 12px 0; gap: 8px; }
@media(min-width: 741px) {
  .usage-row { grid-template-columns: minmax(140px, 2fr) minmax(94px, 1fr) repeat(4, minmax(72px, 1fr)); gap: 12px; }
}
@media(max-width: 740px) {
  .usage-heading { align-items: start; gap: 8px; }
  .usage-heading h2 { font: var(--dialog-title); }
  .usage-totals b { font-size: 19px; line-height: 24px; }
  .usage-totals > div { padding: 10px 8px; }
  .breakdown { flex-wrap: wrap; }
  .breakdown .tabs { width: 100%; }
  .breakdown .tabs button { flex: 1; padding-inline: 4px; }
  .usage-search { flex: 1; min-width: 0; }
  .usage-search input { font-size: 16px; }
  .usage-heading .app-select, .breakdown .app-select { width: 140px; }
  .usage-row .share { grid-column: 1 / -1; display: flex; flex-direction: row; align-items: center; gap: 10px; }
  .share::before { white-space: nowrap; }
  .share progress { flex: 1; min-width: 0; }
  .session-name small { white-space: normal; overflow-wrap: anywhere; }
}
@media(max-width: 480px) {
  .usage-heading { display: grid; grid-template-columns: minmax(0,1fr) auto; align-items: center; }
  .usage-heading > div:first-child { display: contents; }
  .usage-heading p { grid-column: 1 / -1; grid-row: 2; margin: 0; }
  .usage-heading h2 { font: var(--section); letter-spacing: 0; }
}
</style>
