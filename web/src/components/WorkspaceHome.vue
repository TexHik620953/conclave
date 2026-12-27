<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Bot, CircleHelp, Folder, FolderOpen, FolderPlus, Kanban, Pin, PinOff, RefreshCw, Search, Settings2, X } from '@lucide/vue'
import { api } from '../api'
import { openWorkspace, toast } from '../store'
import { routePath } from '../routes'
import AppSelect from './AppSelect.vue'
import Mark from './Mark.vue'
import FolderPicker from './FolderPicker.vue'

const props = defineProps({ records: Array, loading: Boolean, error: String })
const emit = defineEmits(['refresh', 'settings'])
const picker = ref(null)
const confirm = ref(null)
const removing = ref(null)
const removeError = ref('')
const busy = ref('')
const query = ref('')
const search = ref(null)
const sort = ref('recent')
const sortOptions = [
  { value: 'recent', label: 'Last opened' },
  { value: 'name', label: 'Name A–Z' },
]
const pins = ref([])
const pinKey = 'conclave.pinnedWorkspaces'
try {
  const saved = JSON.parse(localStorage.getItem(pinKey))
  if (Array.isArray(saved)) pins.value = saved
} catch { /* Storage is optional. */ }
function pin(id) {
  pins.value = pins.value.includes(id) ? pins.value.filter(x => x !== id) : [...pins.value, id]
  try { localStorage.setItem(pinKey, JSON.stringify(pins.value)) } catch { toast('Pins will only last until you leave this page.') }
}
const groups = computed(() => {
  const q = query.value.trim().toLowerCase()
  const matches = props.records.filter(w => [w.name, w.key, w.path].some(s => s?.toLowerCase().includes(q)))
  if (sort.value === 'name') matches.sort((a,b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
  else matches.sort((a,b) => Date.parse(b.last_opened) - Date.parse(a.last_opened))
  return [
    { title: 'Pinned', items: matches.filter(w => pins.value.includes(w.id)) },
    { title: sort.value === 'name' ? 'Projects' : 'Recent', items: matches.filter(w => !pins.value.includes(w.id)) },
  ].filter(g => g.items.length)
})
const shortcuts = [
  ['questions', 'pending_questions', 'question', CircleHelp],
  ['agents', 'running_agents', 'agent', Bot],
  ['board', 'open_tasks', 'task', Kanban],
]
function timestamp(value) {
  const date = new Date(value)
  const now = new Date()
  return date.toDateString() === now.toDateString()
    ? date.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
    : date.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: now.getFullYear() === date.getFullYear() ? undefined : 'numeric' })
}
async function visit(event, ws, view = 'chat') {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
  event.preventDefault()
  if (busy.value) return
  busy.value = ws.id
  try { await openWorkspace(ws.path, false, view) }
  catch (e) { toast(`${ws.name}: ${e.message}`, 'error') }
  finally { busy.value = '' }
}
function askRemove(ws) {
  removing.value = ws
  removeError.value = ''
  confirm.value.showModal()
}
async function forget() {
  if (busy.value) return
  const ws = removing.value
  busy.value = ws.id
  try {
    await api.forgetWorkspace(ws.id)
    if (pins.value.includes(ws.id)) pin(ws.id)
    confirm.value.close()
    emit('refresh')
    toast(`${ws.name} removed from the list`)
  } catch (e) { removeError.value = e.message }
  finally { busy.value = '' }
}
function shortcut(event) {
  if (event.key === '/' && search.value && !event.target.matches('input,textarea,select') && !document.querySelector('dialog[open]')) {
    event.preventDefault()
    search.value.focus()
  }
}
onMounted(() => window.addEventListener('keydown', shortcut))
onUnmounted(() => window.removeEventListener('keydown', shortcut))
</script>

<template>
  <div class="home">
    <header class="home-bar">
      <div class="home-bar-inner">
        <div class="brand"><Mark/>Conclave</div>
        <button class="btn ghost" :disabled="!!busy" @click="emit('settings')"><Settings2/>Settings</button>
      </div>
    </header>
    <main>
      <div v-if="error" class="home-error" role="alert">
        <span>Couldn’t load workspaces. {{ error }}</span>
        <button class="btn" :disabled="loading" @click="emit('refresh')">Retry</button>
      </div>
      <div v-if="!records.length && loading" class="blank" role="status"><span class="spinner"></span> Loading workspaces…</div>
      <template v-else-if="records.length || !error">
        <div class="home-heading" :class="{ welcome: !records.length }">
          <div v-if="!records.length" class="folder-art" aria-hidden="true"><FolderOpen/></div>
          <div class="home-intro">
            <h1>{{ records.length ? 'Workspaces' : 'Open your first workspace' }}</h1>
            <p>{{ records.length ? 'Open a project to continue your chats, tasks and team runs.' : 'Choose a project folder to start a chat or plan work with your team.' }}</p>
          </div>
          <div class="actions">
            <button class="btn primary" :disabled="!!busy" @click="picker.show(false)"><FolderOpen/>Open folder</button>
            <button class="btn" :disabled="!!busy" @click="picker.show(true)"><FolderPlus/>Create folder</button>
          </div>
        </div>
        <template v-if="records.length">
          <div class="tools">
            <label class="find"><Search/>
              <input ref="search" v-model="query" type="search" aria-label="Search workspaces" placeholder="Search by name, key or path" @keydown.esc="query = ''"/>
              <kbd v-if="!query">/</kbd>
            </label>
            <AppSelect class="home-sort" :model-value="sort" :options="sortOptions" aria-label="Sort workspaces"
              @change="value => sort = value" />
            <button class="icon-btn" title="Refresh workspaces" aria-label="Refresh workspaces" :disabled="loading" @click="emit('refresh')"><RefreshCw/></button>
          </div>
          <section v-for="group in groups" :key="group.title">
            <h2><Pin v-if="group.title === 'Pinned'"/>{{ group.title }} <span>{{ group.items.length }}</span></h2>
            <ul>
              <li v-for="ws in group.items" :key="ws.id" :aria-busy="busy === ws.id">
                <a class="project" :href="routePath({ workspace: ws })" @click="visit($event, ws)">
                  <span class="folder" :class="{ live: ws.active }"><Folder/></span>
                  <span class="identity">
                    <span class="name-line"><strong :title="ws.name">{{ ws.name }}</strong>
                      <span v-if="ws.active" class="running">Active</span>
                    </span>
                    <small :title="ws.path"><bdi>{{ ws.path }}</bdi></small>
                  </span>
                </a>
                <div v-if="ws.pending_questions || ws.running_agents || ws.open_tasks" class="links">
                  <template v-for="[view, field, label, icon] in shortcuts" :key="view">
                    <a v-if="ws[field]" :href="routePath({ workspace: ws, view })" :class="view"
                      :aria-label="`${ws.name}: ${ws[field]} ${label}${ws[field] === 1 ? '' : 's'}`" @click="visit($event, ws, view)">
                      <component :is="icon"/>{{ ws[field] }} {{ label }}{{ ws[field] === 1 ? '' : 's' }}
                    </a>
                  </template>
                </div>
                <time :datetime="ws.last_opened" :title="new Date(ws.last_opened).toLocaleString()">{{ busy === ws.id ? 'Working…' : timestamp(ws.last_opened) }}</time>
                <div class="row-buttons">
                  <button class="icon-btn" :aria-pressed="pins.includes(ws.id)" :aria-label="`Pin ${ws.name}`" :title="pins.includes(ws.id) ? 'Unpin' : 'Pin to top'" @click="pin(ws.id)">
                    <PinOff v-if="pins.includes(ws.id)"/><Pin v-else/>
                  </button>
                  <button class="icon-btn" :disabled="!!busy || ws.active" :aria-label="`Remove ${ws.name} from list`"
                    :title="ws.active ? 'Stop active work before removing' : 'Remove from list'" @click="askRemove(ws)"><X/></button>
                </div>
              </li>
            </ul>
          </section>
          <div v-if="!groups.length" class="blank" role="status">
            <p>No matching workspaces</p><button class="btn ghost" @click="query = ''; search.focus()">Clear search</button>
          </div>
        </template>
      </template>
    </main>
    <FolderPicker ref="picker"/>
    <dialog ref="confirm" aria-labelledby="remove-title" @cancel="busy && $event.preventDefault()">
      <h2 id="remove-title">Remove {{ removing?.name }} from the list?</h2>
      <p>Your files, conversations and tasks will stay in the project folder.</p>
      <code>{{ removing?.path }}</code>
      <p v-if="removeError" role="alert">{{ removeError }}</p>
      <div class="actions">
        <button class="btn ghost" :disabled="!!busy" autofocus @click="confirm.close()">Cancel</button>
        <button class="btn danger" :disabled="!!busy" @click="forget">Remove from list</button>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.home {
  height: 100%;
  overflow: auto;
  padding: 0 0 48px;
  background: var(--bg);
}
.home-bar { width: 100%; border-bottom: 1px solid var(--border-soft); background: var(--bg); }
.home-bar-inner, main { width: min(100%, 1088px); margin-inline: auto; padding-inline: var(--page-inset); }
.home-bar-inner { min-height: 64px; display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.home-heading, .actions, .tools, .find, .project, .links, .links a, .row-buttons, .home-error { display: flex; align-items: center; gap: 8px; }
.home-heading, .home-error { justify-content: space-between; }
.home-bar .btn { min-height: var(--control); padding: 0 12px; border-color: transparent; }
main { padding-top: 48px; }
.home-heading { flex-wrap: wrap; gap: 16px; }
.home-intro { display: grid; gap: 8px; }
.home-intro p { font: var(--body); color: var(--muted); }
h1 { font: var(--display); letter-spacing: -1px; }
.welcome { flex-direction: column; justify-content: center; text-align: center; min-height: 64dvh; }
.welcome p { max-width: 400px; margin-inline: auto; font: var(--reading); }
.welcome .actions { margin-top: 8px; }
.folder-art { display: grid; place-items: center; width: 64px; height: 64px; color: var(--accent); margin-bottom: 8px; background: rgba(var(--accent-rgb), .1); border-radius: 16px; }
.folder-art .lucide { height: 32px; width: 32px; }
.tools { margin: 32px 0 24px; }
.find, .tools .icon-btn { background: var(--bg-2); border: 1px solid var(--border); height: var(--control); border-radius: var(--radius-control); color: var(--muted); padding: 0 12px; }
.find { min-width: 0; flex: 1; cursor: text; }
.find:focus-within { border-color: var(--accent); box-shadow: 0 0 0 2px #73e5c124; }
.home .find input:focus-visible { outline: none; }
.find input { min-width: 0; width: 100%; padding: 0; background: transparent; border: 0; outline: none; color: var(--text); font-size: 13px; }
.find input::placeholder { color: var(--dim); }
kbd { border: 1px solid var(--border); border-radius: 5px; padding: 0 6px; }
.home-sort { width: 150px; flex: none; }
.tools .icon-btn { width: 40px; }
section + section { margin-top: 24px; }
section h2 { display: flex; align-items: center; gap: 8px; font: var(--section); margin-bottom: 12px; }
h2 span { color: var(--muted); font: var(--caption); background: var(--panel-2); border-radius: 6px; padding: 2px 6px; }
ul { padding: 0; margin: 0; border-radius: var(--radius); border: 1px solid var(--border-soft); background: var(--panel); }
li { display: grid; grid-template-columns: minmax(0,1fr) auto 88px auto; align-items: center; gap: 12px; padding-right: 14px; }
li:first-child { border-radius: 14px 14px 0 0; }
li:last-child { border-bottom-left-radius: 14px; border-bottom-right-radius: 14px; }
li + li { border-top: 1px solid var(--border-soft); }
li:hover, li:focus-within { background: var(--panel-2); }
a { text-decoration: none; color: inherit; border-radius: 7px; }
a:focus-visible { outline: 2px solid var(--accent); }
.project { padding: 16px; gap: 12px; min-width: 0; }
.folder { flex: none; width: 40px; height: 40px; display: grid; place-items: center; border-radius: 10px; background: var(--panel-3); color: var(--muted); }
.folder .lucide { width: 20px; height: 20px; }
.live, .project:hover .folder { color: var(--accent); background: #223832; }
.identity { min-width: 0; display: flex; flex-direction: column; gap: 4px; }
.name-line { display: flex; align-items: center; gap: 9px; }
strong, small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
strong { font-size: 15px; font-weight: 590; }
small { direction: rtl; text-align: left; color: var(--muted); font: var(--caption); }
.running { color: var(--green); font: var(--caption); }
.links { flex-wrap: wrap; gap: 4px; }
.links a { color: var(--muted); gap: 4px; padding: 8px; font: var(--caption); background: var(--bg-2); }
.links a:hover, .icon-btn:hover:not(:disabled) { background: var(--panel-3); color: var(--text); }
.links .questions { color: var(--yellow); }
.links .lucide, .row-buttons .lucide { width: 15px; height: 15px; }
time { grid-column: 3; color: var(--dim); font-size: 12px; text-align: right; }
.row-buttons { gap: 2px; }
.row-buttons button { color: var(--dim); background: transparent; }
.row-buttons [aria-pressed=true] { color: var(--accent); }
.blank { text-align: center; color: var(--muted); padding: 48px 0; }
.blank p { margin-bottom: 12px; }
.home-error, [role=alert] { color: var(--red); margin-bottom: 18px; overflow-wrap: anywhere; }
dialog { padding: 24px; width: min(440px,92vw); background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 16px; overflow-wrap: anywhere; }
dialog::backdrop { background: #030609aa; }
dialog h2 { font: var(--dialog-title); }
dialog p { color: var(--muted); margin: 12px 0; }
dialog code { font-size: 12px; color: var(--dim); }
dialog .actions { justify-content: flex-end; margin-top: 24px; }
@media(max-width: 820px) {
  li { grid-template-columns: minmax(0,1fr) auto auto; gap: 0 8px; padding-right: 8px; }
  .links { grid-row: 2; grid-column: 1/-1; margin: 0 0 12px 12px; }
  time { grid-column: 2; }
  .project { padding: 15px 12px; gap: 10px; }
}
@media(max-width: 740px) {
  main { padding-top: 24px; }
  .home-bar-inner { min-height: 56px; }
  dialog { padding: 16px; }
  dialog .actions { flex-wrap: wrap; }
}
@media(max-width: 580px) {
  .home-heading .actions, .tools { width: 100%; flex-wrap: wrap; gap: 8px; }
  .home-heading .btn { flex: 1; white-space: nowrap; padding: 11px 6px; font-size: 12px; }
  .tools { margin: 20px 0; }
  .find { flex-basis: 100%; }
  kbd, time { display: none; }
  .home-sort { width: auto; flex: 1; }
  li { grid-template-columns: minmax(0,1fr) auto; padding-right: 4px; gap: 0; }
  .row-buttons button { width: 40px; height: 40px; }
  .folder { width: 32px; height: 32px; }
  strong { white-space: normal; overflow-wrap: anywhere; font-size: 14px; }
  .find input { font-size: 16px; }
}
</style>
