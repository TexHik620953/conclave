<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChartNoAxesColumn, ChevronRight } from '@lucide/vue'
import { api } from '../api'
import { store, toast } from '../store'

const tab = ref('models')
const loading = ref(false)
const error = ref('')
const models = ref([])
const sessions = ref([])
const titles = ref({})
const expanded = ref({})
let requestVersion = 0
let refreshTimer = null

const totals = computed(() => {
  const list = tab.value === 'models' ? models.value : sessions.value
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
const countLabel = computed(() => tab.value === 'models' ? 'Models' : 'Sessions')
const countValue = computed(() => tab.value === 'models' ? models.value.length : sessions.value.length)

function scheduleRefresh() {
  clearTimeout(refreshTimer)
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
  clearTimeout(refreshTimer)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
watch(tab, () => load())
watch(() => store.usageRevision, scheduleRefresh)

async function load(silent = false) {
  if (!store.workspace) return
  if (silent && loading.value) return
  const version = ++requestVersion
  const group = tab.value
  if (!silent) {
    loading.value = true
    error.value = ''
  }
  try {
    const data = await api.usage(store.workspace.id, group)
    if (version !== requestVersion) return
    if (group === 'models') models.value = data.models || []
    else {
      sessions.value = data.sessions || []
      titles.value = data.titles || {}
    }
    if (silent) error.value = ''
  } catch (e) {
    if (version !== requestVersion) return
    if (!silent) {
      error.value = e.message
      toast(e.message, 'error')
    }
  } finally {
    if (version === requestVersion && !silent) loading.value = false
  }
}
function fmt(n) {
  n = n || 0
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M'
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k'
  return String(n)
}
function pct(row) {
  return row.context_window ? Math.min(100, (row.last_context || 0) / row.context_window * 100) : 0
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
      <div><h2>Usage</h2><p>Token usage, context, cache and reasoning across models and sessions</p></div>
      <div class="tabs" role="tablist" aria-label="Usage grouping">
        <button role="tab" :aria-selected="tab === 'models'" :class="{ active: tab === 'models' }" @click="tab = 'models'">By model</button>
        <button role="tab" :aria-selected="tab === 'sessions'" :class="{ active: tab === 'sessions' }" @click="tab = 'sessions'">By session</button>
      </div>
    </header>

    <div class="usage-totals">
      <div><span>Input</span><b>{{ fmt(totals.input) }}</b><small>{{ totals.cached ? fmt(totals.cached) + ' cached' : 'No cached tokens' }}</small></div>
      <div><span>Output</span><b>{{ fmt(totals.output) }}</b><small>{{ totals.reasoning ? fmt(totals.reasoning) + ' reasoning' : 'No reasoning tokens' }}</small></div>
      <div><span>Requests</span><b>{{ totals.requests }}</b><small>{{ totals.avg ? fmt(totals.avg) + ' tokens / request' : 'No requests yet' }}</small></div>
      <div><span>{{ countLabel }}</span><b>{{ countValue }}</b><small>{{ tab === 'models' ? 'models with usage' : 'sessions with usage' }}</small></div>
    </div>

    <div v-if="error" class="usage-alert" role="alert">
      <span>Couldn’t load usage. {{ error }}</span>
      <button class="btn small" :disabled="loading" @click="load()">Retry</button>
    </div>

    <div v-if="tab === 'models' && !(error && !models.length)" class="usage-table">
      <div class="usage-row head">
        <span>Provider / model</span><span>Context</span><span>Input</span><span>Output</span><span>Requests</span><span>Sessions</span>
      </div>
      <div v-for="r in models" :key="r.provider + '/' + r.model" class="usage-row">
        <span class="model-cell"><b :title="r.model">{{ r.model }}</b><small>{{ r.provider }}</small></span>
        <span class="ctx-cell" :title="`${Math.round(pct(r))}% of context window used`">
          <span class="ctx-line"><span>{{ fmt(r.last_context) }} / {{ fmt(r.context_window) }}</span><em>{{ Math.round(pct(r)) }}%</em></span>
          <span class="ctx-track"><i :style="{ width: pct(r) + '%' }"></i></span>
        </span>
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

    <div v-else-if="tab !== 'models' && !(error && !sessions.length)" class="session-usage-list">
      <article v-for="s in sessions" :key="sessionKey(s)" class="session-usage-card" :class="{ open: expanded[sessionKey(s)] }">
        <button class="session-usage-head" :aria-expanded="!!expanded[sessionKey(s)]" @click="toggle(sessionKey(s))">
          <span class="session-chevron"><ChevronRight/></span>
          <span class="session-name"><b :title="sessionTitle(s.session_id)">{{ sessionTitle(s.session_id) }}</b><small>{{ sessionSubtitle(s) }}</small></span>
          <span class="session-num"><b>{{ fmt(s.input_tokens) }}</b><small>input</small></span>
          <span class="session-num"><b>{{ fmt(s.output_tokens) }}</b><small>output</small></span>
          <span class="session-num"><b>{{ s.requests }}</b><small>requests</small></span>
          <span class="ctx-cell session-ctx" :title="`${Math.round(pct(s))}% of context window used`">
            <span class="ctx-line"><span>{{ fmt(s.last_context) }} / {{ fmt(s.context_window) }}</span><em>{{ Math.round(pct(s)) }}%</em></span>
            <span class="ctx-track"><i :style="{ width: pct(s) + '%' }"></i></span>
          </span>
        </button>
        <div v-if="expanded[sessionKey(s)]" class="session-usage-body">
          <div class="session-model-row head"><span>Model</span><span>Input</span><span>Output</span><span>Requests</span><span>Context</span></div>
          <div v-for="m in s.models" :key="m.provider + '/' + m.model" class="session-model-row">
            <span class="model-cell"><b :title="m.model">{{ m.model }}</b><small>{{ m.provider }}</small></span>
            <span class="usage-num" data-label="Input"><b>{{ fmt(m.input_tokens) }}</b><small v-if="m.cached_tokens">{{ fmt(m.cached_tokens) }} cached</small></span>
            <span class="usage-num" data-label="Output"><b>{{ fmt(m.output_tokens) }}</b><small v-if="m.reasoning_tokens">{{ fmt(m.reasoning_tokens) }} reasoning</small></span>
            <span class="usage-num" data-label="Requests"><b>{{ m.requests }}</b></span>
            <span class="ctx-cell" :title="`${Math.round(pct(m))}% of context window used`">
              <span class="ctx-line"><span>{{ fmt(m.last_context) }} / {{ fmt(m.context_window) }}</span><em>{{ Math.round(pct(m)) }}%</em></span>
              <span class="ctx-track"><i :style="{ width: pct(m) + '%' }"></i></span>
            </span>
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
  </section>
</template>
