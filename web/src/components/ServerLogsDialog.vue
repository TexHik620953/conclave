<script setup>
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChevronRight, Copy, RefreshCw, Search, X } from '@lucide/vue'
import { api } from '../api'
import { store } from '../store'
import AppDialog from './AppDialog.vue'

const query = ref('')
const issues = ref(false)
const entries = ref([])
const total = ref(0)
const persistent = ref(null)
const loading = ref(false)
const error = ref('')
const copyStatus = ref('')
const list = ref(null)
const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const day = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })
let request, timer, copyTimer
let limit = 50

async function load(more = false) {
  clearTimeout(timer)
  request?.abort()
  request = new AbortController()
  const { signal } = request
  loading.value = true
  error.value = copyStatus.value = ''
  try {
    const data = await api.logs({ id: store.workspace?.id || '', q: query.value.trim(), issues: issues.value, limit }, signal)
    if (signal.aborted) return
    entries.value = data.logs
    total.value = data.total
    persistent.value = data.persistent
    if (!more) list.value?.scrollTo(0, 0)
  } catch (e) {
    if (!signal.aborted) error.value = e.message
  } finally { if (!signal.aborted) loading.value = false }
}
watch([query, issues], () => {
  request?.abort()
  clearTimeout(timer)
  limit = 50
  loading.value = true
  timer = setTimeout(load, 160)
})
async function copy() {
  try {
    await navigator.clipboard.writeText(entries.value.map(e => JSON.stringify(e)).join('\n'))
    copyStatus.value = 'Copied'
  } catch { copyStatus.value = 'Copy failed' }
  clearTimeout(copyTimer)
  copyTimer = setTimeout(() => { copyStatus.value = '' }, 2000)
}
onMounted(() => load())
onBeforeUnmount(() => { request?.abort(); clearTimeout(timer); clearTimeout(copyTimer) })
</script>

<template>
  <AppDialog open panel-class="logs-modal" title-id="server-logs-title" initial-focus="input" fallback-focus=".logs-link" @close="store.logsOpen = false">
    <header class="modal-head">
      <div><h3 id="server-logs-title">Server logs</h3>
        <p>{{ store.workspace ? `${store.workspace.project.name} and server events` : 'Server events only' }} · Newest first</p>
      </div>
      <button class="modal-close" aria-label="Close server logs" @click="store.logsOpen = false"><X/></button>
    </header>
    <div class="journal-controls">
      <label class="field"><Search/><input v-model="query" type="search" aria-label="Search server logs" placeholder="Search events, task or session ID" @keydown.esc="query && ($event.stopPropagation(), $event.preventDefault(), query = '')"/></label>
      <button class="btn small" :aria-pressed="issues" @click="issues = !issues">Issues only</button>
      <button class="icon-btn" aria-label="Refresh logs" title="Refresh logs" :disabled="loading" @click="load()"><RefreshCw/></button>
    </div>
    <div ref="list" class="journal-list" tabindex="0" aria-label="Log entries" :aria-busy="loading">
      <p v-if="error" role="alert">{{ error }} <button class="link-btn" @click="load()">Retry</button></p>
      <p v-else-if="!entries.length">{{ loading ? 'Loading events…' : query ? 'No matching events.' : issues ? 'No recent warnings or errors.' : 'No events recorded yet.' }}</p>
      <details v-for="e in entries" :key="e.time" class="journal-entry">
        <summary>
          <ChevronRight/>
          <time :datetime="e.time" :title="new Date(e.time).toLocaleString()">{{ day.format(new Date(e.time)) }} · {{ clock.format(new Date(e.time)) }}</time>
          <span :class="['journal-level', e.level]">{{ e.level }}</span>
          <span class="journal-area">{{ e.area }}</span>
          <span class="journal-message">{{ e.message }}<small v-if="e.task"> · {{ e.task }}</small></span>
          <small v-if="e.duration_ms">{{ e.duration_ms }} ms</small>
        </summary>
        <dl>
          <div v-for="key in ['time', 'workspace', 'session', 'run', 'task'].filter(k => e[k])" :key="key">
            <dt>{{ key }}</dt><dd>{{ e[key] }}</dd>
          </div>
        </dl>
      </details>
      <button v-if="!error && entries.length < total" class="btn ghost" :disabled="loading" @click="limit += 50; load(true)">Show earlier events</button>
    </div>
    <footer>
      <span role="status">{{ loading ? 'Loading…' : `${entries.length} of ${total} events` }}<template v-if="persistent !== null"> · {{ persistent ? 'Saved locally' : 'In memory only' }}</template></span>
      <button class="btn small" :disabled="!entries.length || loading || !!error" @click="copy"><Copy/>{{ copyStatus || 'Copy shown' }}</button>
    </footer>
  </AppDialog>
</template>

<style>
.logs-modal { width: min(940px, 100%); height: min(720px, 90dvh); }
.logs-modal .modal-head > div { min-width: 0; overflow-wrap: anywhere; }
.journal-controls { display: flex; align-items: center; gap: 12px; padding: 12px 20px; }
.journal-controls .field { position: relative; flex: 1; }
.journal-controls .field svg { position: absolute; top: 12px; left: 12px; color: var(--muted); }
.journal-controls .field input { padding-left: 36px; }
.journal-controls .btn[aria-pressed=true] { border-color: var(--yellow); color: var(--yellow); }
.journal-list { background: var(--bg); flex: 1; min-height: 0; overflow: auto; overscroll-behavior: contain; }
.journal-list > p, .journal-list > button { display: block; margin: 24px auto; text-align: center; color: var(--muted); }
.journal-list > [role=alert] { color: var(--red); }
.journal-entry { border-top: 1px solid var(--border-soft); }
.journal-entry summary { display: grid; grid-template-columns: 16px 132px 68px 84px minmax(0,1fr) auto; align-items: center; gap: 10px; padding: 12px 20px; cursor: pointer; font: var(--label); outline-offset: -2px; }
.journal-entry[open], .journal-entry summary:hover { background: var(--panel); }
.journal-entry[open] summary svg { transform: rotate(90deg); }
.journal-entry time, .journal-entry small, .journal-entry svg, .journal-area, .logs-modal footer span { color: var(--muted); font: var(--caption); font-variant-numeric: tabular-nums; }
.journal-level { font: var(--caption); text-transform: capitalize; color: var(--accent-2); }
.journal-level.error { color: var(--red); }
.journal-level.warning { color: var(--yellow); }
.journal-message { overflow-wrap: anywhere; }
.journal-entry dl { margin: 0; padding: 0 20px 16px 46px; }
.journal-entry dl div { display: grid; grid-template-columns: 96px minmax(0,1fr); gap: 8px; padding-top: 4px; font: var(--caption); }
.journal-entry dt { text-transform: capitalize; color: var(--muted); }
.journal-entry dd { margin: 0; font: 12px/18px ui-monospace, monospace; overflow-wrap: anywhere; user-select: all; }
.logs-modal > footer { display: flex; justify-content: space-between; align-items: center; gap: 12px; padding: 12px 20px; border-top: 1px solid var(--border-soft); }
.logs-modal > footer button { flex: none; }
@media (max-width: 740px) {
  .journal-controls { padding: 8px 12px; gap: 6px; }
  .journal-entry summary { padding: 12px; grid-template-columns: 16px minmax(0,auto) auto auto; gap: 6px; }
  .journal-entry .journal-message { grid-column: 2 / -1; }
  .journal-entry summary > small { grid-column: 2 / -1; }
  .journal-entry dl { padding-inline: 12px; }
  .journal-entry dl div { grid-template-columns: 72px minmax(0,1fr); }
  .journal-controls .btn { padding-inline: 6px; }
}
@media (max-height: 480px) {
  .logs-modal .modal-head p { display: none; }
  .logs-modal > .modal-head, .logs-modal > footer, .logs-modal .journal-controls { padding-block: 4px; }
}
</style>
