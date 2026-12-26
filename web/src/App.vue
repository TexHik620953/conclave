<script setup>
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowUp, ArrowUpRight, Bot, ChartNoAxesColumn, Check, ChevronDown, ChevronRight, ChevronsUpDown, CircleHelp, Cpu, Folder, FolderOpen, History, House, Kanban, Menu, MessageSquare, Plus, Search, Settings2, SquareTerminal, Users, X } from '@lucide/vue'
import { readRoute, routePath } from './routes'
import { modeLabel, newLabel, titleOf } from './conversations'
import ChatHistory from './components/ChatHistory.vue'
import Mark from './components/Mark.vue'
import ModelStatus from './components/ModelStatus.vue'
import { api, connectGlobalEvents } from './api'
import {
  applyPayload, closeWorkspace, compactSession, newSession, openSession, openWorkspace,
  openLogs, refreshBoard, store, switchEffort, toast,
} from './store'

const ChatView = defineAsyncComponent(() => import('./components/ChatView.vue'))
const BoardView = defineAsyncComponent(() => import('./components/BoardView.vue'))
const ConfigView = defineAsyncComponent(() => import('./components/ConfigView.vue'))
const QuestionsView = defineAsyncComponent(() => import('./components/QuestionsView.vue'))
const AgentsView = defineAsyncComponent(() => import('./components/AgentsView.vue'))
const UsageView = defineAsyncComponent(() => import('./components/UsageView.vue'))

const pathInput = ref('')
const browser = ref({ path: '', parent: '', dirs: [] })
const historyPanel = ref(null)
const workspaceRecords = ref([])
const booting = ref(false)
const modelPicker = ref(null)
const modelSearchEl = ref(null)
const modelSearch = ref('')
const forgetArmed = ref('')
const globalConfigOpen = ref(false)
const foldersOpen = ref(false)
const pages = [
  ['chat', modeLabel('build'), MessageSquare], ['conclave', modeLabel('conclave'), Users], ['board', 'Board', Kanban],
  ['questions', 'Questions', CircleHelp], ['agents', 'Agents', Bot],
  ['usage', 'Usage', ChartNoAxesColumn],
]
const pageMap = Object.fromEntries(pages.map(p => [p[0], p]))
const groups = [
  ['Conversations', ['chat', 'conclave']],
  ['Project', ['board', 'questions']],
  ['Activity', ['agents', 'usage']],
]
const menuOpen = ref(false)
const menuButton = ref(null)
const menuClose = ref(null)
const narrow = window.matchMedia('(max-width: 1000px)')
function closeMenu() {
  if (!menuOpen.value) return
  menuOpen.value = false
  requestAnimationFrame(() => menuButton.value?.focus())
}
watch(menuOpen, open => {
  if (open) menuClose.value?.focus()
}, { flush: 'post' })

const session = computed(() => store.state?.session)
const isConclave = computed(() => session.value?.mode === 'conclave')
const activePage = computed(() => store.view === 'chat' && isConclave.value ? 'conclave' : store.view)
const changingPage = ref(false)
const restoring = ref(false)
const ready = ref(false)
const slowLoad = ref(false)
const pendingShell = computed(() => !ready.value || (booting.value && !store.workspace))
let slowTimer
let fontsPromise
async function fontsReady() {
  if (!document.fonts) return
  fontsPromise ??= Promise.all([
    document.fonts.load('400 16px "Inter Variable"', 'Workspaces \u041f\u0440\u043e\u0432\u0435\u0440\u043a\u0430'),
    document.fonts.load('600 32px "Inter Variable"', 'Workspaces'),
  ]).catch(() => {})
  await Promise.race([fontsPromise, new Promise(resolve => setTimeout(resolve, 1200))])
}
watch(pendingShell, pending => {
  clearTimeout(slowTimer)
  if (pending) slowTimer = setTimeout(() => { slowLoad.value = true }, 250)
  else if (slowLoad.value) slowTimer = setTimeout(() => { slowLoad.value = false }, 220)
}, { immediate: true })
async function navigate(key) {
  if (key !== 'chat' && key !== 'conclave') { store.view = key; return }
  const mode = key === 'chat' ? 'build' : 'conclave'
  if (session.value?.mode !== mode) {
    changingPage.value = true
    try { if (!await openSession('', mode)) return }
    finally { changingPage.value = false }
  }
  store.view = 'chat'
}
const effectiveModel = computed(() => isConclave.value ? (store.profile?.master?.model || store.profile?.agent?.model || '') : (session.value?.model || ''))
const sessionTitle = computed(() => titleOf(session.value))
const modelName = computed(() => {
  const ref = effectiveModel.value || ''
  return ref.split('/').slice(1).join('/') || ref
})
const filteredModels = computed(() => {
  const q = modelSearch.value.toLowerCase().trim()
  return store.models.filter(m => m.toLowerCase().includes(q))
})
const groupedModels = computed(() => {
  const groups = new Map()
  for (const ref of filteredModels.value) {
    const provider = ref.split('/')[0] || ''
    if (!groups.has(provider)) groups.set(provider, [])
    groups.get(provider).push({
      ref,
      provider,
      name: ref.includes('/') ? ref.slice(ref.indexOf('/') + 1) : ref,
    })
  }
  return [...groups.entries()].map(([provider, items]) => ({ provider, items }))
})

onMounted(() => {
  narrow.addEventListener('change', closeMenu)
  try { localStorage.removeItem('conclave.recent') } catch {}
  window.addEventListener('conclave-command', onCommand)
  window.addEventListener('conclave-config-warning', onConfigWarning)
  window.addEventListener('popstate', restoreRoute)
  store.globalDisconnect = connectGlobalEvents(handleGlobalEvent)
  restoreRoute()
})
let navigating = false
let restorePending = false
async function restoreRoute() {
  if (navigating) { restorePending = true; return }
  navigating = true
  restoring.value = true
  const route = readRoute(new URL(location.href))
  if (route.legacy) history.replaceState(null, '', '/')
  modelPicker.value?.close()
  store.logsOpen = false
  historyPanel.value?.close()
  closeMenu()
  try {
    globalConfigOpen.value = route.global
    store.configTab = route.tab
    if (!route.workspace && !route.legacy) {
      closeWorkspace()
      await Promise.all([loadRecent(), loadDir('')])
      return
    }
    const field = route.byId ? 'id' : 'slug'
    if (route.legacy || store.workspace?.[field] !== route.workspace) {
      await loadRecent()
      const path = route.legacy || workspaceRecords.value.find(ws => ws[field] === route.workspace)?.path
      if (!path) throw new Error('Workspace not found. Open its folder to reconnect.')
      await openWorkspace(path, false)
    }
    const mode = ['build', 'conclave'].includes(route.mode) ? route.mode : ''
    if ((route.session && route.session !== session.value?.id) || (mode && mode !== session.value?.mode)) {
      if (!await openSession(route.session, mode)) return
    }
    store.view = route.view
  } catch (e) {
    toast(e.message, 'error')
    closeWorkspace()
    await loadDir('')
  } finally {
    navigating = false
    restoring.value = false
    if (!ready.value) await fontsReady()
    ready.value = true
    if (restorePending) {
      restorePending = false
      restoreRoute()
    } else syncRoute(true)
  }
}
onBeforeUnmount(() => {
  clearTimeout(slowTimer)
  narrow.removeEventListener('change', closeMenu)
  window.removeEventListener('popstate', restoreRoute)
  window.removeEventListener('conclave-command', onCommand)
  window.removeEventListener('conclave-config-warning', onConfigWarning)
  if (store.globalDisconnect) store.globalDisconnect()
  closeWorkspace()
})

watch([() => store.view, () => store.workspace?.id], ([v, id]) => {
  if (v === 'board' && id) refreshBoard().catch(e => toast(e.message, 'error'))
})
watch(() => routePath(store, globalConfigOpen.value), () => {
  closeMenu()
  if (!navigating) syncRoute()
})

function onConfigWarning(event) {
  for (const warning of event.detail || []) {
    toast('config saved but not applied: ' + warning, 'error')
  }
}

function syncRoute(replace = false) {
  const path = routePath(store, globalConfigOpen.value)
  if (path === location.pathname + location.search + location.hash) return
  if (replace) history.replaceState(null, '', path)
  else history.pushState(null, '', path)
}
function switchWorkspace() {
  closeWorkspace()
  loadRecent()
  if (!browser.value.path) loadDir('')
}
async function forgetWorkspace(id) {
  try {
    await api.clearWorkspace(id, 'forget')
    toast('Workspace removed from recent projects')
    await loadRecent()
  } catch (e) { toast(e.message, 'error') }
}

function handleGlobalEvent(ev) {
  if (!ev || !ev.workspace_id) return
  if (store.workspace && ev.workspace_id === store.workspace.id) return
  const source = store.workspaceNames[ev.workspace_id] || ev.workspace_id
  const notify = (msg) => toast(msg, 'info', source)
  if (ev.type === 'question.created' || ev.type === 'question.escalated') notify('new question: ' + (ev.text || 'agent needs input'))
  else if (ev.type === 'board.changed' || ev.type === 'task.finished') notify(ev.text || 'task updated')
  else if (ev.type === 'run.phase_changed') { const p = ev.payload?.phase; if (p === 'completed' || p === 'failed') notify('run ' + p) }
  if (!store.workspace) loadRecent()
}

async function loadRecent() {
  try {
    const data = await api.workspaces()
    workspaceRecords.value = data.workspaces || []
    store.workspaceNames = Object.fromEntries(workspaceRecords.value.map(w => [w.id || w.path, w.name]))
  } catch (e) { toast(e.message, 'error') }
}

async function loadDir(path) {
  try {
    browser.value = await api.fs(path)
    pathInput.value = browser.value.path
  } catch (e) { toast(e.message, 'error') }
}

async function enterDir(name) {
  const p = browser.value.path.endsWith('/') ? browser.value.path + name : browser.value.path + '/' + name
  await loadDir(p)
}

async function open(path, create) {
  if (booting.value) return
  if (!path.trim()) { toast('workspace path is required', 'error'); return }
  booting.value = true
  try {
    await openWorkspace(path, create)
  } catch (e) { toast(e.message, 'error') }
  finally { booting.value = false }
}

function onCommand(ev) {
  const text = (ev.detail || '').trim()
  if (text.startsWith('/models')) openModels()
  else if (text.startsWith('/board')) store.view = 'board'
  else if (text.startsWith('/usage')) store.view = 'usage'
  else if (text.startsWith('/new')) newSession()
  else if (text.startsWith('/compact')) compactSession()
  else if (text.startsWith('/help')) toast('Enter sends · Shift+Enter adds a new line · type / for commands')
  else toast('Unknown command. Try /models, /board, /usage, /new, /compact')
}

function openModels() {
  if (isConclave.value) {
    store.configTab = 'profiles'
    store.view = 'config'
    return
  }
  modelSearch.value = ''
  modelPicker.value.showModal()
  nextTick(() => modelSearchEl.value?.focus())
}
async function chooseModel(model) {
  modelPicker.value.close()
  try {
    const payload = await api.setModel(store.workspace.id, model)
    applyPayload(payload, false)
  } catch (e) { toast(e.message, 'error') }
}
const efforts = ['low', 'medium', 'high', 'ultra']
const effortOpen = ref(false)
const effortButton = ref(null)
const effortMenu = ref(null)
async function toggleEffort() {
  if (store.busy) return
  if (effortOpen.value) {
    effortOpen.value = false
    return
  }
  effortOpen.value = true
  await nextTick()
  effortMenu.value?.querySelector('.effort-option.active, .effort-option')?.focus()
}
function closeEffort(restore = false) {
  if (!effortOpen.value) return
  effortOpen.value = false
  if (restore) nextTick(() => effortButton.value?.focus())
}
async function chooseEffort(value) {
  closeEffort()
  effortButton.value?.focus()
  if (value === session.value?.effort) return
  await switchEffort(value)
}
function onEffortFocusOut(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) closeEffort()
}
function onEffortKeydown(event) {
  if (event.key === 'Escape' && effortOpen.value) {
    event.preventDefault()
    event.stopPropagation()
    closeEffort(true)
    return
  }
  if (!effortOpen.value) return
  const items = [...(effortMenu.value?.querySelectorAll('.effort-option') || [])]
  if (!items.length) return
  const index = items.indexOf(document.activeElement)
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const step = event.key === 'ArrowDown' ? 1 : -1
    items[(index + step + items.length) % items.length]?.focus()
  } else if (event.key === 'Home' || event.key === 'End') {
    event.preventDefault()
    items[event.key === 'Home' ? 0 : items.length - 1]?.focus()
  }
}
watch(() => store.busy, busy => { if (busy) closeEffort() })
</script>

<template>
  <div v-if="slowLoad" class="app-splash" :class="{ leave: !pendingShell }" role="status" :aria-hidden="!pendingShell" :aria-busy="pendingShell">
    <Mark/><span v-if="pendingShell">Loading workspace?</span>
  </div>

  <template v-if="ready && !booting">
  <div v-if="globalConfigOpen" class="global-config-page">
    <header class="global-config-head">
      <button class="workspace-back" @click="globalConfigOpen = false">← Workspaces</button>
      <span>Global configuration</span>
    </header>
    <ConfigView />
  </div>

  <div v-else-if="!store.workspace" class="workspace-screen">
    <div class="workspace-glow"></div>
    <main class="workspace-card">
      <div class="ws-hero">
        <div class="landing-bar">
          <div class="brand big"><Mark/>Conclave</div>
          <button class="btn ghost" @click="globalConfigOpen = true"><Settings2/> Settings</button>
        </div>
        <h1>Workspaces</h1>
        <p class="lead">Open a local project to work with your coding agents.</p>
      </div>

      <div class="path-panel">
        <div class="workspace-path-label"><label for="workspace-path"><FolderOpen/> Project folder</label>
          <div class="path-row">
            <input id="workspace-path" v-model="pathInput" placeholder="/path/to/workspace" spellcheck="false" @keyup.enter="open(pathInput, false)" />
            <button class="btn primary" :aria-busy="booting" @click="open(pathInput, false)">Open path <ArrowUpRight/></button>
            <button class="btn" :aria-busy="booting" @click="open(pathInput, true)"><Plus/> Create workspace</button>
          </div>
        </div>
        <button class="browse-toggle" :aria-expanded="foldersOpen" aria-controls="folders" @click="foldersOpen = !foldersOpen">Browse folders <ChevronDown/></button>
        <div v-show="foldersOpen" id="folders" class="browser">
          <div class="browser-head">
            <button class="icon-btn" aria-label="Parent folder" @click="loadDir(browser.parent)"><ArrowUp/></button>
            <span>{{ browser.path }}</span>
            <button class="icon-btn" aria-label="Home folder" @click="loadDir('')"><House/></button>
          </div>
          <div class="dir-list">
            <button v-for="d in browser.dirs" :key="d" class="dir-row" @click="enterDir(d)">
              <Folder/><span>{{ d }}</span>
            </button>
            <div v-if="!browser.dirs?.length" class="muted">No subdirectories</div>
          </div>
        </div>
      </div>

      <section class="workspaces-section">
        <div class="section-head">
          <h3>Recent workspaces</h3>
          <span>{{ workspaceRecords.length }}</span>
        </div>
        <div v-if="workspaceRecords.length" class="workspace-grid">
          <div v-for="ws in workspaceRecords" :key="ws.path" :class="['workspace-card-item', { active: ws.active }]" @click="open(ws.path, false)">
            <div class="ws-card-top"><Folder/><span class="ws-key">{{ ws.key }}</span><span :class="['ws-state', ws.state]">{{ ws.state }}</span></div>
            <button class="ws-name" @click.stop="open(ws.path, false)">{{ ws.name }}</button>
            <small>{{ ws.path }}</small>
            <div v-if="ws.active || ws.pending_questions || ws.open_tasks" class="ws-counters">
              <span v-if="ws.running_agents">{{ ws.running_agents }} agents</span>
              <span v-if="ws.open_tasks">{{ ws.open_tasks }} tasks</span>
              <span v-if="ws.pending_questions">{{ ws.pending_questions }} questions</span>
            </div>
            <span class="ws-date">{{ new Date(ws.last_opened).toLocaleString() }}</span>
            <button class="ws-forget" @click.stop="forgetArmed === ws.path ? forgetWorkspace(ws.id) : forgetArmed = ws.path">{{ forgetArmed === ws.path ? 'Confirm removal' : 'Remove from recent' }}</button>
          </div>
        </div>
        <div v-else class="workspace-empty">
          <Folder/>
          <b>No workspaces yet</b>
          <p>Choose a folder above and create your first workspace.</p>
        </div>
      </section>
    </main>
  </div>

  <div v-else class="app-shell" :data-mode="session?.mode || 'build'" :data-view="activePage" @keydown.esc="closeMenu">
    <div v-if="menuOpen" class="menu-shade" @click="closeMenu"></div>
    <aside id="workspace-menu" class="sidebar" :class="{ expanded: menuOpen }">
      <button ref="menuClose" class="menu-close icon-btn" aria-label="Close navigation" @click="closeMenu"><X/></button>
      <div class="brand"><Mark/>Conclave</div>
      <button class="project-pill" :title="store.workspace.path" @click="switchWorkspace">
        <Folder/><b>{{ store.workspace.project?.name }}</b><ChevronsUpDown/>
      </button>

      <nav class="nav" @click="closeMenu">
        <template v-for="[group, keys] in groups" :key="group">
          <span class="nav-group">{{ group }}</span>
          <button v-for="key in keys" :key="key" :class="{ active: activePage === key }" :aria-current="activePage === key ? 'page' : undefined" :disabled="changingPage || restoring" @click="navigate(key)">
            <component :is="pageMap[key][2]"/>{{ pageMap[key][1] }}
            <em v-if="store.counters[key]" class="nav-count">{{ store.counters[key] }}</em>
            <em v-if="key === 'board' && store.board.queue?.running" class="live"></em>
          </button>
        </template>
      </nav>

      <div class="side-bottom">
        <button class="logs-link" @click="closeMenu(); openLogs()"><SquareTerminal/> Server logs</button>
        <button class="settings-link" :class="{ active: store.view === 'config' }" @click="closeMenu(); store.view = 'config'"><Settings2/> Settings</button>
        <div class="connection"><span :class="{ dot: true, on: store.connected }"></span>{{ store.connected ? 'Server connected' : 'Server offline' }}</div>
      </div>
    </aside>

    <main class="main" :inert="menuOpen" :key="store.workspace.id">
      <header class="topbar">
        <div class="topbar-title">
          <div class="topbar-crumb">
            <button ref="menuButton" class="menu-open icon-btn" aria-controls="workspace-menu" :aria-expanded="menuOpen" aria-label="Open navigation" @click="menuOpen = true"><Menu/></button>
            <button class="workspace-back" :title="store.workspace.path" @click="switchWorkspace">{{ store.workspace.project?.name }}</button>
            <ChevronRight class="slash"/>
          </div>
          <div class="title-line" :class="{ 'has-session': store.view === 'chat' && session }">
            <h1>{{ pages.find(([key]) => key === activePage)?.[1] || 'Settings' }}</h1>
            <template v-if="store.view === 'chat' && session">
              <ChevronRight class="slash"/>
              <span class="session-title" :title="sessionTitle">
                <span>{{ sessionTitle }}</span>
              </span>
            </template>
          </div>
        </div>
        <div class="topbar-controls" v-if="store.view === 'chat'">
          <button class="btn ghost history-trigger" aria-label="History" title="History" @click="historyPanel.show()"><History/> History</button>
          <button class="btn new-chat" :disabled="store.busy || changingPage || restoring" @click="newSession()"><Plus/> {{ newLabel(session?.mode) }}</button>
        </div>
      </header>

      <div class="content">
        <ChatView v-if="store.view === 'chat'" :key="`${session?.id}:${session?.mode}`">
          <template #status>
            <ModelStatus v-if="effectiveModel.includes('/')" :workspace="store.workspace.id" :model="effectiveModel"/>
          </template>
          <template #default>
          <button class="model-btn" :disabled="store.busy" :aria-haspopup="isConclave ? undefined : 'dialog'" :title="isConclave ? 'Configure the team in Profiles' : 'Choose chat model'" @click="openModels">
            <Cpu/><span><b>{{ isConclave ? `Team settings · ${modelName || 'Choose model'}` : modelName || 'Choose model' }}</b></span><Settings2 v-if="isConclave"/><ChevronDown v-else/>
          </button>
          <div v-if="!isConclave" class="effort-wrap" @focusout="onEffortFocusOut" @keydown="onEffortKeydown">
            <button ref="effortButton" type="button" class="effort" aria-label="Reasoning effort" title="Reasoning effort"
              aria-haspopup="listbox" :aria-expanded="effortOpen" :disabled="store.busy" @click="toggleEffort">
              <span>{{ session?.effort || 'medium' }}</span><ChevronDown class="effort-chevron"/>
            </button>
            <div v-if="effortOpen" ref="effortMenu" class="effort-menu" role="listbox" aria-label="Reasoning effort">
              <button v-for="value in efforts" :key="value" type="button" role="option"
                :class="['effort-option', { active: session?.effort === value }]" :aria-selected="session?.effort === value"
                @click="chooseEffort(value)">
                <span>{{ value }}</span>
                <Check v-if="session?.effort === value"/>
              </button>
            </div>
          </div>
          </template>
        </ChatView>
        <BoardView v-else-if="store.view === 'board'" />
        <QuestionsView v-else-if="store.view === 'questions'" />
        <UsageView v-else-if="store.view === 'usage'" />
        <AgentsView v-else-if="store.view === 'agents'" />
        <ConfigView v-else />
      </div>
    </main>

    <ChatHistory ref="historyPanel" />
    <div v-if="store.logsOpen" class="modal-backdrop" @click.self="store.logsOpen=false">
      <div class="modal logs-modal">
        <header><div><h3>Server logs</h3><p class="muted">In-memory log of API and agent requests</p></div><button @click="store.logsOpen=false">×</button></header>
        <pre class="logs-content">{{ store.logs.length ? store.logs.join('\n') : 'No log entries yet.' }}</pre>
        <footer><button class="btn ghost" @click="store.logsOpen=false">Close</button></footer>
      </div>
    </div>

    <dialog ref="modelPicker" aria-label="Chat model" class="history-dialog model-dialog" @click.self="modelPicker.close()" @keydown.esc.prevent="modelPicker.close()" @cancel.prevent="modelPicker.close()">
      <div>
        <header class="dialog-head">
          <span class="dialog-icon"><Cpu/></span>
          <div class="dialog-heading">
            <h2>Chat model</h2>
            <p>Choose the model for this conversation.</p>
          </div>
          <button class="icon-btn" aria-label="Close" @click="modelPicker.close()"><X/></button>
        </header>
        <label class="model-search">
          <Search/>
          <input ref="modelSearchEl" v-model="modelSearch" type="search" aria-label="Search models" placeholder="Search by model or provider" autofocus/>
          <kbd>Esc</kbd>
        </label>
        <div class="history-results">
          <section v-for="group in groupedModels" :key="group.provider" class="model-group">
            <h3>{{ group.provider }} <em>{{ group.items.length }}</em></h3>
            <button v-for="m in group.items" :key="m.ref" :class="{ current: m.ref === effectiveModel }" @click="chooseModel(m.ref)">
              <Cpu/><span><b>{{ m.name }}</b><small>{{ m.ref }}</small></span>
              <small v-if="m.ref === effectiveModel" class="model-current"><Check/>Current</small>
            </button>
          </section>
          <div v-if="!filteredModels.length" class="model-empty">
            <Cpu/>
            <b>No matching models</b>
            <span>Try another name, or add models in Settings.</span>
          </div>
        </div>
        <footer><button class="btn" @click="modelPicker.close(); store.configTab='providers'; store.view='config'"><Settings2/> Manage providers & models</button></footer>
      </div>
    </dialog>
  </div>
  </template>
  <div class="toasts" aria-live="polite">
    <div v-for="t in store.toasts" :key="t.id" :class="['toast', t.kind]"><small v-if="t.source">{{ t.source }}</small><span>{{ t.message }}</span></div>
  </div>
</template>
