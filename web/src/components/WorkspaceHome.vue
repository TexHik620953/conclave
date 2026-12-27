<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { Bot, CircleHelp, Folder, FolderOpen, FolderPlus, Kanban, Pin, RefreshCw, Search, SearchX, X } from '@lucide/vue'
import { api } from '../api'
import { openWorkspace, toast } from '../store'
import { routePath } from '../routes'
import { pin, pins } from '../workspacePins'
import AppSelect from './AppSelect.vue'
import FolderPicker from './FolderPicker.vue'
import WorkspaceActions from './WorkspaceActions.vue'

const props = defineProps({ records: Array, loading: Boolean, error: String, filter: String, heading: String })
const emit = defineEmits(['refresh', 'reset'])
const picker = ref(null)
const confirm = ref(null)
const removing = ref(null)
const scope = ref('forget')
const confirmation = ref('')
const destructive = computed(() => scope.value !== 'forget')
const removalLabel = computed(() => ({ forget: 'Remove from list', data: 'Move data to Trash', folder: 'Move folder to Trash' })[scope.value])
const needsName = computed(() => scope.value === 'folder')
const confirmed = computed(() => !needsName.value || confirmation.value === removing.value?.name)
const removeError = ref('')
const busy = ref('')
const query = ref('')
const search = ref(null)
const list = ref(null)
const sort = ref('recent')
const sortOptions = [
  { value: 'recent', label: 'Last opened' },
  { value: 'name', label: 'Name A–Z' },
]
const empty = {
  pinned: ['No pinned projects', 'Pin a project in All projects to keep it at the top of the list.'],
  running: ['Nothing running', 'Projects with a running agent, team or queue appear here.'],
  questions: ['No pending questions', 'Projects waiting for your input appear here.'],
}
const needle = computed(() => query.value.trim().toLowerCase().replaceAll('\\', '/'))
const pinned = ws => pins.value.includes(ws.id)
const rows = computed(() => {
  const q = needle.value
  const matches = props.records.filter(ws => {
    if (props.filter === 'pinned' && !pinned(ws)) return false
    if (props.filter === 'running' && !ws.active && !ws.running_agents) return false
    if (props.filter === 'questions' && !ws.pending_questions) return false
    return !q || [ws.name, ws.key, ws.path].some(s => s?.toLowerCase().replaceAll('\\', '/').includes(q))
  })
  return matches.sort((a,b) => Number(pinned(b)) - Number(pinned(a)) || (sort.value === 'name'
    ? a.name.localeCompare(b.name, undefined, { numeric: true })
    : Date.parse(b.last_opened) - Date.parse(a.last_opened)))
})
const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' })
function timestamp(value) {
  const date = new Date(value)
  const now = new Date()
  return date.toDateString() === now.toDateString()
    ? clock.format(date)
    : date.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: now.getFullYear() === date.getFullYear() ? undefined : 'numeric' })
}
async function visit(event, ws, view = 'chat', mode = '') {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
  event.preventDefault()
  if (busy.value) return
  busy.value = ws.id
  try { await openWorkspace(ws.path, false, view, mode) }
  catch (e) { toast(`${ws.name}: ${e.message}`, 'error') }
  finally { busy.value = '' }
}
function askRemove(ws, trash) {
  removing.value = ws
  scope.value = trash ? 'data' : 'forget'
  confirmation.value = ''
  removeError.value = ''
  confirm.value.showModal()
}
async function remove() {
  const ws = removing.value
  if (busy.value || !confirmed.value) return
  busy.value = ws.id
  try {
    if (destructive.value) await api.trashWorkspace(ws, scope.value, needsName.value ? confirmation.value : ws.name)
    else await api.forgetWorkspace(ws.id)
    if (pinned(ws)) pin(ws.id)
    confirm.value.close()
    search.value?.focus()
    emit('refresh')
    toast(destructive.value ? `${scope.value === 'folder' ? ws.name : 'Conclave data for ' + ws.name} moved to Trash` : `${ws.name} removed from the list`, 'success')
  } catch (e) {
    removeError.value = e.message
    confirmation.value = ''
    emit('refresh')
  }
  finally { busy.value = '' }
}
function clearSearch() {
  query.value = ''
  list.value?.scrollTo(0, 0)
}
function showPicker(create) {
  if (!busy.value) picker.value.show(create)
}
defineExpose({ showPicker, busy: computed(() => !!busy.value), clearSearch })
watch(() => props.filter, clearSearch)
watch([sort, needle], () => list.value?.scrollTo(0, 0))
function shortcut(event) {
  if (event.key !== '/' || event.ctrlKey || event.altKey || event.metaKey || !search.value ||
      event.target.matches('input,textarea,select') || search.value.closest('[inert]') ||
      document.querySelector('dialog[open], :popover-open')) return
  event.preventDefault()
  search.value.select()
}
function focusRow(index) {
  if (index < 0) search.value?.focus()
  else list.value?.querySelectorAll('a.project')[index]?.focus()
}
function searchKey(event) {
  if (event.isComposing || !rows.value.length) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    focusRow(0)
  } else if (event.key === 'Enter' && needle.value) {
    if (rows.value.length === 1) list.value.querySelector('a.project').click()
    else focusRow(0)
  }
}
async function togglePin(ws, index, button) {
  pin(ws.id)
  await nextTick()
  if (button.isConnected) button.focus()
  else focusRow(Math.min(index, rows.value.length - 1))
}
onMounted(() => window.addEventListener('keydown', shortcut))
onUnmounted(() => window.removeEventListener('keydown', shortcut))
</script>

<template>
  <div class="home">
    <div v-if="error" class="home-error" role="alert">
      <span>Couldn’t load workspaces. {{ error }}</span>
      <button class="btn" :disabled="loading" @click="emit('refresh')">Retry</button>
    </div>
    <div v-if="!records.length && loading" class="blank" role="status">Loading workspaces…</div>
    <div v-else-if="!records.length && !error" class="blank welcome">
      <FolderOpen/>
      <h2>Open your first workspace</h2>
      <p>Choose a project folder to start a chat or plan work with your team. Conversations and tasks stay in that folder.</p>
      <div class="actions">
        <button class="btn primary" @click="showPicker(false)"><FolderOpen/>Open folder</button>
        <button class="btn" @click="showPicker(true)"><FolderPlus/>Create folder</button>
      </div>
    </div>
    <template v-else-if="records.length">
      <div class="tools">
        <h2>{{ heading }}</h2>
        <div class="find">
          <Search/>
          <input ref="search" v-model="query" type="search" aria-label="Search workspaces" placeholder="Search projects" autocomplete="off" spellcheck="false"
            @keydown="searchKey" @keydown.esc.prevent="clearSearch"/>
          <button v-if="query" class="icon-btn" aria-label="Clear search field" @click="clearSearch(); search.focus()"><X/></button>
          <kbd v-else>/</kbd>
        </div>
        <AppSelect class="home-sort" v-model="sort" :options="sortOptions" aria-label="Sort workspaces"/>
        <button class="icon-btn refresh" title="Refresh workspaces" aria-label="Refresh workspaces" :disabled="loading" @click="emit('refresh')"><RefreshCw/></button>
      </div>
      <div v-if="!rows.length" class="blank" role="status">
        <SearchX v-if="needle"/><Pin v-else-if="filter === 'pinned'"/><CircleHelp v-else-if="filter === 'questions'"/><Bot v-else/>
        <h3>{{ needle ? 'No matching projects' : empty[filter]?.[0] }}</h3>
        <p>{{ needle ? 'Try another project name, key or folder path.' : empty[filter]?.[1] }}</p>
        <button v-if="needle" class="btn ghost" @click="clearSearch(); search.focus()">Clear search</button>
        <button v-else class="btn ghost" @click="emit('reset')">Show all projects</button>
      </div>
      <div v-else ref="list" class="project-list">
        <div class="columns" aria-hidden="true">
          <span>Project</span><span>Activity</span><span>Last opened</span>
        </div>
        <ul :aria-label="heading">
          <li v-for="(ws, index) in rows" :key="ws.id" :aria-busy="busy === ws.id">
            <a class="project" :href="routePath({ workspace: ws })" @click="visit($event, ws)"
              @keydown.down.prevent="focusRow(index + 1)" @keydown.up.prevent="focusRow(index - 1)"
              @keydown.esc.stop="search.focus()">
              <span class="folder"><Folder/></span>
              <span class="identity">
                <strong>{{ ws.name }}</strong>
                <small><bdi>{{ ws.path }}</bdi></small>
              </span>
            </a>
            <div class="project-state">
              <span v-if="busy === ws.id" role="status">Working…</span>
              <template v-else>
                <a v-if="ws.pending_questions" class="questions" :href="routePath({ workspace: ws, view: 'questions' })" @click="visit($event, ws, 'questions')">
                  {{ ws.pending_questions }} {{ ws.pending_questions === 1 ? 'question' : 'questions' }}
                </a>
                <a v-if="ws.running_agents || ws.active" class="agents" :href="routePath({ workspace: ws, view: 'agents' })" @click="visit($event, ws, 'agents')">
                  {{ ws.running_agents ? `${ws.running_agents} ${ws.running_agents === 1 ? 'agent' : 'agents'}` : 'Running' }}
                </a>
                <span v-if="!ws.pending_questions && !ws.active && !ws.running_agents">{{ ws.open_tasks ? `${ws.open_tasks} open ${ws.open_tasks === 1 ? 'task' : 'tasks'}` : 'Idle' }}</span>
              </template>
            </div>
            <time :datetime="ws.last_opened" :title="new Date(ws.last_opened).toLocaleString()">{{ timestamp(ws.last_opened) }}</time>
            <a class="board" :href="routePath({ workspace: ws, view: 'board' })" :aria-label="`${ws.name}: Board`" @click="visit($event, ws, 'board')"><Kanban/>Board</a>
            <div class="actions">
              <button class="icon-btn pin" :aria-pressed="pinned(ws)" :aria-label="`Pin ${ws.name}`" :title="pinned(ws) ? 'Unpin' : 'Pin to top'" @click="togglePin(ws, index, $event.currentTarget)"><Pin/></button>
              <WorkspaceActions :workspace="ws" :busy="!!busy" @remove="askRemove(ws, $event)" @open="(event, mode) => visit(event, ws, 'chat', mode)"/>
            </div>
          </li>
        </ul>
      </div>
    </template>
    <FolderPicker ref="picker"/>
    <dialog ref="confirm" aria-labelledby="remove-title" @cancel="busy && $event.preventDefault()">
      <header>
        <h2 id="remove-title">{{ destructive ? 'Delete project' : 'Remove from list?' }}</h2>
        <button class="icon-btn" aria-label="Close dialog" :disabled="!!busy" autofocus @click="confirm.close()"><X/></button>
      </header>
      <div class="remove-target">
        <Folder/><div><b>{{ removing?.name }}</b><code>{{ removing?.path }}</code></div>
      </div>
      <p v-if="!destructive">Your files, conversations and tasks will stay in the project folder.</p>
      <fieldset v-if="destructive" :disabled="!!busy" @change="confirmation = ''; removeError = ''">
        <legend>What should move to the server’s Trash?</legend>
        <label><input v-model="scope" type="radio" name="scope" value="data"/>
          <span>Conclave data only<small>Keep your source files and Git history.</small></span>
        </label>
        <label><input v-model="scope" type="radio" name="scope" value="folder" :disabled="!!removing?.folder_protection"/>
          <span>Entire project folder<small>{{ removing?.folder_protection || 'Includes all files, uncommitted changes and Git history.' }}</small></span>
        </label>
      </fieldset>
      <p v-if="scope === 'data'" class="detail">Moves <b>.conclave</b> with chats, tasks, settings, backups and managed worktrees. The project leaves this list.</p>
      <label v-if="needsName" class="confirmation">Type <b>{{ removing?.name }}</b> to confirm
        <input v-model="confirmation" :disabled="!!busy" autocomplete="off" spellcheck="false" aria-label="Confirm project name"/>
      </label>
      <p v-if="removeError" role="alert">{{ removeError }}</p>
      <div class="actions">
        <button class="btn ghost" :disabled="!!busy" @click="confirm.close()">Cancel</button>
        <button class="btn" :class="{ danger: destructive }" :disabled="!!busy || !confirmed" @click="remove">{{ busy ? 'Working…' : removalLabel }}</button>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.home {
  height: 100%; padding: 24px var(--page-inset); display: flex; flex-direction: column; gap: 20px;
  overflow: auto; container-type: inline-size;
}
.tools, .actions, .home-error, .find, .project, .board { display: flex; align-items: center; gap: 8px; }
.tools { flex: none; }
.tools h2 { margin-right: auto; letter-spacing: -1px; }
.home-sort { width: 148px; }
.find, .refresh { background: var(--bg-2); border: 1px solid var(--border); height: var(--control); border-radius: var(--radius-control); color: var(--muted); }
.refresh { width: var(--control); }
.find { padding: 0 10px 0 12px; width: min(32%, 320px); min-width: 0; }
.find:focus-within { border-color: var(--accent); box-shadow: 0 0 0 2px #73e5c124; }
.find input { width: 100%; min-width: 0; padding: 0; background: transparent; border: 0; outline: none; color: var(--text); font-size: 13px; }
.find input::placeholder { color: var(--dim); }
.find input::-webkit-search-cancel-button { display: none; }
.find button { margin-right: -6px; flex: none; }
kbd { color: var(--dim); border: 1px solid var(--border); border-radius: 5px; padding: 1px 6px; font: var(--caption); }
.project-list { min-height: 184px; overflow: auto; border: 1px solid var(--border-soft); border-radius: var(--radius); background: var(--panel); scroll-padding: 48px 0 8px; }
ul { padding: 0; margin: 0; }
li, .columns {
  display: grid; grid-template-columns: minmax(0, 1fr) 16% 14% 88px 72px;
  align-items: center; gap: 16px; padding-inline: 20px 12px;
}
.columns { min-height: 40px; position: sticky; top: 0; z-index: 1; background: var(--bg-2); font: var(--caption); color: var(--muted); }
li { border-top: 1px solid var(--border-soft); }
li:hover, li:focus-within { background: var(--panel-2); }
a { text-decoration: none; color: inherit; border-radius: 6px; }
.project { padding-block: 16px; gap: 14px; min-width: 0; outline-offset: -2px; }
.folder { flex: none; display: grid; place-items: center; width: 36px; height: 36px; color: var(--muted); background: var(--panel-2); border: 1px solid var(--border); border-radius: 9px; }
.folder svg { width: 18px; height: 18px; }
.project:is(:hover, :focus-visible) .folder { color: var(--accent); border-color: rgba(var(--accent-rgb), .4); }
.identity { min-width: 0; display: grid; gap: 4px; }
strong, small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
strong { font: var(--body); font-weight: 600; }
small { direction: rtl; text-align: left; color: var(--dim); }
.project-state, time { color: var(--muted); font: var(--label); font-weight: 400; font-variant-numeric: tabular-nums; }
.project-state { display: flex; flex-direction: column; align-items: flex-start; overflow-wrap: anywhere; }
.project-state a { padding-block: 4px; }
.project-state a:hover { text-decoration: underline; }
.questions { color: var(--yellow); }
.agents { color: var(--accent); }
.board { justify-content: center; font: var(--label); min-height: 36px; color: var(--muted); border: 1px solid var(--border); border-radius: var(--radius-control); }
.board:hover { color: var(--text); background: var(--panel-3); }
.actions { justify-content: flex-end; }
li .actions { gap: 4px; }
.pin, .find button { background: transparent; color: var(--dim); }
.pin[aria-pressed=true] { color: var(--accent); }
.pin[aria-pressed=true] svg { fill: currentColor; }
.pin:hover, .find button:hover { color: var(--text); background: var(--panel-3); }
.blank { margin: auto; padding: 24px 0; display: grid; justify-items: center; gap: 12px; text-align: center; }
.blank > svg { width: 48px; height: 48px; padding: 12px; border-radius: 12px; background: rgba(var(--accent-rgb), .1); color: var(--accent); }
.blank p { max-width: 400px; color: var(--muted); }
.blank .actions { flex-wrap: wrap; justify-content: center; margin-top: 8px; }
.home-error, [role=alert] { color: var(--red); overflow-wrap: anywhere; }
dialog { padding: 22px; width: min(492px,94vw); background: var(--panel); border: 1px solid var(--border); color: var(--text); border-radius: 16px; overflow-wrap: anywhere; }
dialog::backdrop { background: #030609aa; }
dialog header, .remove-target { display: flex; align-items: center; gap: 12px; }
dialog header { justify-content: space-between; }
dialog header button { background: transparent; color: var(--muted); }
dialog h2 { font: var(--dialog-title); }
.remove-target { margin: 16px 0 20px; padding: 12px; background: var(--bg-2); border-radius: 8px; }
.remove-target svg { width: 20px; height: 20px; color: var(--muted); }
dialog p { color: var(--muted); margin: 12px 0; }
dialog .detail { font: var(--caption); }
dialog code { font: var(--caption); color: var(--dim); display: block; margin-top: 4px; }
dialog .actions { margin-top: 20px; padding-top: 16px; border-top: 1px solid var(--border-soft); flex-wrap: wrap; }
dialog .danger { background: #43282c; border-color: #88494d; }
dialog .danger:hover:not(:disabled) { background: #593338; }
fieldset { margin: 16px 0; padding: 0; border: 0; min-width: 0; display: grid; gap: 4px; }
legend { padding: 0; margin-bottom: 10px; font-weight: 600; }
fieldset label { padding: 10px 12px; border: 1px solid transparent; border-radius: 8px; display: flex; align-items: flex-start; gap: 10px; cursor: pointer; }
fieldset label:hover { background: var(--panel-2); }
fieldset label:has(:checked) { background: var(--panel-2); border-color: var(--border); }
fieldset label:has(:disabled) { color: var(--dim); cursor: default; }
fieldset input { accent-color: var(--accent); flex: none; margin: 3px 0; }
fieldset small { display: block; margin-top: 4px; white-space: normal; direction: ltr; color: var(--muted); }
.confirmation input { margin-top: 8px; width: 100%; height: 40px; border: 1px solid var(--border); border-radius: 8px; padding: 0 12px; background: var(--bg); }
@container (max-width: 860px) {
  li, .columns { padding-inline: 12px 8px; gap: 10px; grid-template-columns: minmax(0, 1fr) 110px 96px 80px 72px; }
  .project { gap: 10px; }
}
@container (max-width: 680px) {
  .tools { flex-wrap: wrap; }
  .tools h2 { width: 100%; margin-bottom: 4px; }
  .find { flex: 1; }
  kbd, .columns { display: none; }
  .find input { font-size: 16px; }
  .project-list { scroll-padding-top: 8px; }
  li { grid-template-columns: minmax(0, 1fr) auto auto; gap: 4px 10px; padding: 12px; }
  li:first-child { border-top: 0; }
  .project { grid-column: 1 / 3; padding-block: 4px; }
  strong { white-space: normal; overflow-wrap: anywhere; }
  li .actions { grid-column: 3; grid-row: 1; gap: 0; }
  .pin { width: 40px; height: 40px; }
  .board { grid-column: 3; grid-row: 2; }
  .project-state, time { font: var(--caption); }
  .project-state { flex-direction: row; flex-wrap: wrap; gap: 4px 10px; }
  .project-state a { padding-block: 8px; }
  dialog { padding: 14px; }
  dialog .btn { padding-inline: 8px; font-size: 12px; }
  .confirmation input { font-size: 16px; }
}
@container (max-width: 440px) {
  .tools h2 { flex: 1; width: auto; font-size: 20px; margin: 0; }
  .find { flex-basis: 100%; order: 1; }
  .home-sort { width: 132px; }
  .home-sort :deep(.app-select-trigger) { padding-inline: 8px; }
  .folder { display: none; }
  .welcome .btn { padding-inline: 8px; font-size: 12px; }
}
@media(max-height: 480px) {
  .home { padding-block: 12px; gap: 12px; }
  .project-list { min-height: auto; overflow: visible; }
  .columns { position: static; border-radius: 12px 12px 0 0; }
}
</style>
