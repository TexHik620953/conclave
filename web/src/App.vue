<script setup>
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Activity, Bell, Bot, ChartNoAxesColumn, ChevronDown, ChevronRight, CircleHelp, Cpu, FolderOpen, FolderPlus, Folders, History, Kanban, Menu, MessageSquare, PanelLeftClose, PanelLeftOpen, Pin, Plus, Settings2, SquareTerminal, TriangleAlert, Users, X } from '@lucide/vue'
import { modeLabel, newLabel, titleOf } from './conversations'
import ChatHistory from './components/ChatHistory.vue'
import Notifications from './components/Notifications.vue'
import WorkspaceHome from './components/WorkspaceHome.vue'
import Mark from './components/Mark.vue'
import ModelStatus from './components/ModelStatus.vue'
import ModelPickerDialog from './components/ModelPickerDialog.vue'
import EffortMenu from './components/EffortMenu.vue'
import ProjectBindingDialog from './components/ProjectBindingDialog.vue'
import WorkspaceSwitcher from './components/WorkspaceSwitcher.vue'
import { useRecentWorkspaces } from './composables/useRecentWorkspaces'
import { useGlobalEvents } from './composables/useGlobalEvents'
import { useWorkspaceRoute } from './composables/useWorkspaceRoute'
import {
  closeWorkspace, newSession, openSession, openWorkspace,
  openLogs, refreshBoard, retryStaleResources, store, toast,
} from './store'

const ChatView = defineAsyncComponent(() => import('./components/ChatView.vue'))
const BoardView = defineAsyncComponent(() => import('./components/BoardView.vue'))
const ConfigView = defineAsyncComponent(() => import('./components/ConfigView.vue'))
const ServerLogsDialog = defineAsyncComponent(() => import('./components/ServerLogsDialog.vue'))
const QuestionsView = defineAsyncComponent(() => import('./components/QuestionsView.vue'))
const AgentsView = defineAsyncComponent(() => import('./components/AgentsView.vue'))
const UsageView = defineAsyncComponent(() => import('./components/UsageView.vue'))

const historyPanel = ref(null)
const modelPicker = ref(null)
const settings = ref(null)
const notifications = ref(null)
const home = ref(null)
const homeFilters = [
  { key: 'all', label: 'All projects', icon: Folders },
  { key: 'pinned', label: 'Pinned', icon: Pin },
  { key: 'running', label: 'Running', icon: Activity },
  { key: 'questions', label: 'Questions', icon: CircleHelp },
]
const homeFilter = shallowRef(homeFilters[0])
const globalConnected = ref(false)
const connected = computed(() => store.workspace ? store.connected : globalConnected.value)
const canLeaveSettings = () => settings.value?.canLeave() ?? true
const globalConfigOpen = ref(false)
const inSettings = computed(() => globalConfigOpen.value || store.view === 'config')
const { workspaceRecords, recentError, recentLoading, loadRecent, scheduleReload, dispose: disposeRecents } = useRecentWorkspaces()
const pages = [
  ['chat', modeLabel('build'), MessageSquare], ['conclave', modeLabel('conclave'), Users], ['board', 'Board', Kanban],
  ['questions', 'Questions', CircleHelp], ['agents', 'Agents', Bot],
  ['usage', 'Usage', ChartNoAxesColumn],
]
const pageMap = Object.fromEntries(pages.map(p => [p[0], p]))
const groups = [
  ['Conversations', ['chat', 'conclave']],
  ['Project', ['board', 'questions', 'agents', 'usage']],
]
const compact = ref(false)
const sidebarKey = 'conclave.compactSidebar'
try { compact.value = localStorage.getItem(sidebarKey) === 'true' } catch { /* Optional preference */ }
function toggleSidebar() {
  compact.value = !compact.value
  try { localStorage.setItem(sidebarKey, String(compact.value)) } catch { /* Optional preference */ }
}
const recentSessions = computed(() => store.sessions.filter(s => s.title !== 'New session').slice(0, 5))
const menuOpen = ref(false)
const menuButton = ref(null)
const menuClose = ref(null)
const workspaceSwitcher = ref(null)
const narrow = window.matchMedia('(max-width: 1000px)')
function closeMenu() {
  if (!menuOpen.value) return
  menuOpen.value = false
  requestAnimationFrame(() => menuButton.value?.focus())
}
function closeWorkspaceMenu(restore = false) {
  workspaceSwitcher.value?.close(restore)
}
async function switchRecentWorkspace(ws, current) {
  closeMenu()
  if (current || !await canLeaveSettings()) return
  try { await openWorkspace(ws.path, false) }
  catch (e) { toast(`${ws.name}: ${e.message}`, 'error') }
}
function openAllWorkspaces() {
  closeWorkspaceMenu()
  closeMenu()
  switchWorkspace()
}
watch(menuOpen, open => {
  if (open) menuClose.value?.focus()
}, { flush: 'post' })

const session = computed(() => store.state?.session)
const projectBinding = computed(() => store.workspace?.project_binding || null)
const staleResources = computed(() => Object.entries(store.stale || {}).filter(([, value]) => value).map(([key]) => key))
const isConclave = computed(() => session.value?.mode === 'conclave')
const activePage = computed(() => store.view === 'chat' && isConclave.value ? 'conclave' : store.view)
const changingPage = ref(false)
const slowLoad = ref(false)
const { ready, restoring, restoreRoute, isNavigating } = useWorkspaceRoute({
  globalConfigOpen, modelPicker, historyPanel, closeMenu, closeWorkspaceMenu, canLeaveSettings,
  loadRecent, workspaceRecords, recentError, fontsReady,
})
const globalEvents = useGlobalEvents({ globalConfigOpen, isNavigating, scheduleRecentReload: scheduleReload })
const pendingShell = computed(() => !ready.value)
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


async function navigate(key, id = '') {
  if (changingPage.value || restoring.value) return
  if (settings.value && !await canLeaveSettings()) return
  if (key !== 'chat' && key !== 'conclave') { store.view = key; return }
  const mode = key === 'chat' ? 'build' : 'conclave'
  if (session.value?.mode !== mode || (id && session.value?.id !== id)) {
    changingPage.value = true
    try { if (!await openSession(id, mode)) return }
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
onMounted(() => {
  narrow.addEventListener('change', closeMenu)
  window.addEventListener('conclave-command', onCommand)
  window.addEventListener('conclave-config-warning', onConfigWarning)
  store.globalDisconnect = globalEvents.connect(value => { globalConnected.value = value })
  restoreRoute()
})
onBeforeUnmount(() => {
  clearTimeout(slowTimer)
  narrow.removeEventListener('change', closeMenu)
  window.removeEventListener('conclave-command', onCommand)
  window.removeEventListener('conclave-config-warning', onConfigWarning)
  disposeRecents()
  if (store.globalDisconnect) store.globalDisconnect()
  closeWorkspace()
})

watch(() => store.view, v => {
  if (v !== 'board') store.openTaskId = ''
  if (v !== 'questions') store.openQuestionId = ''
}, { flush: 'sync' })
watch([() => store.view, () => store.workspace?.id], ([v, id]) => {
  if (v === 'board' && id) refreshBoard().catch(e => toast(e.message, 'error'))
})
watch([activePage, () => store.workspace?.project?.name, globalConfigOpen, sessionTitle], ([page, project, global, title]) => {
  const section = pageMap[page]?.[1] || 'Settings'
  const label = global ? 'Settings' : !project ? 'Workspaces' : `${store.view === 'chat' ? title + ' · ' : ''}${section} · ${project}`
  document.title = `${label} — Conclave`
}, { immediate: true })

function onConfigWarning(event) {
  for (const warning of event.detail || []) {
    toast('config saved but not applied: ' + warning, 'error')
  }
}

async function switchWorkspace() {
  if (settings.value && !await canLeaveSettings()) return
  closeWorkspaceMenu()
  homeFilter.value = homeFilters[0]
  home.value?.clearSearch()
  globalConfigOpen.value = false
  closeWorkspace()
  loadRecent()
}
function showSettings() {
  closeMenu()
  if (inSettings.value) return
  if (store.workspace) store.view = 'config'
  else {
    store.configTab = 'profiles'
    globalConfigOpen.value = true
  }
}
async function selectHomeFilter(item) {
  if (globalConfigOpen.value) {
    if (!await canLeaveSettings()) return
    globalConfigOpen.value = false
    loadRecent()
  }
  homeFilter.value = item
}

function onCommand(ev) {
  const text = (ev.detail || '').trim()
  if (text === '/models') openModels()
  else if (text === '/board') store.view = 'board'
  else if (text === '/usages' || text === '/usage') {
    store.usageGroup = 'models'
    store.view = 'usage'
  }
  else if (text === '/new') newSession()
  else if (text === '/help') toast('Enter sends · Shift+Enter adds a new line · type / for commands')
  else toast('Unknown command. Try /models, /board, /usage, /new, /compact')
}

function openModels() {
  if (isConclave.value) {
    store.configTab = 'profiles'
    store.view = 'config'
    return
  }
  modelPicker.value?.open()
}
</script>

<template>
  <div v-if="slowLoad" class="app-splash" :class="{ leave: !pendingShell }" role="status" :aria-hidden="!pendingShell" :aria-busy="pendingShell">
    <Mark/><span v-if="pendingShell">Loading workspace…</span>
  </div>

  <template v-if="ready">
  <div class="app-shell" :class="{ compact }" :data-mode="session?.mode || 'build'" :data-view="store.workspace ? activePage : 'home'" @keydown.esc="closeMenu">
    <div v-if="menuOpen" class="menu-shade" @click="closeMenu"></div>
    <aside id="workspace-menu" class="sidebar" :class="{ expanded: menuOpen }">
      <div class="sidebar-head">
        <button class="brand" title="All workspaces" aria-label="All workspaces" :disabled="home?.busy" @click="openAllWorkspaces"><Mark/><span>Conclave</span></button>
        <button class="collapse-sidebar icon-btn" :title="compact ? 'Expand sidebar' : 'Collapse sidebar'" :aria-label="compact ? 'Expand sidebar' : 'Collapse sidebar'" @click="toggleSidebar"><PanelLeftOpen v-if="compact"/><PanelLeftClose v-else/></button>
        <button ref="menuClose" class="menu-close icon-btn" aria-label="Close navigation" @click="closeMenu"><X/></button>
      </div>
      <nav v-if="!store.workspace" class="nav home-nav" aria-label="Workspaces" @click="closeMenu">
        <span class="nav-group"><span>Workspaces</span></span>
        <template v-for="item in homeFilters" :key="item.key">
          <span v-if="item.key === 'running'" class="nav-group"><span>Activity</span></span>
          <button :class="{ active: !globalConfigOpen && homeFilter.key === item.key }" :aria-pressed="!globalConfigOpen && homeFilter.key === item.key"
            :title="item.label" @click="selectHomeFilter(item)">
            <component :is="item.icon"/><span>{{ item.label }}</span>
            <em v-if="item.key === 'questions' && workspaceRecords.some(ws => ws.pending_questions)" class="live" aria-label="Pending questions"></em>
          </button>
        </template>
      </nav>
      <nav v-else class="nav" aria-label="Workspace" @click="closeMenu">
        <template v-for="[group, keys] in groups" :key="group">
          <span class="nav-group"><span>{{ group }}</span></span>
          <button v-for="key in keys" :key="key" :class="{ active: activePage === key }" :data-page="key" :title="pageMap[key][1] + (store.counters[key] ? ` (${store.counters[key]})` : '')" :aria-current="activePage === key ? 'page' : undefined" :disabled="changingPage || restoring" @click="navigate(key)">
            <component :is="pageMap[key][2]"/><span>{{ pageMap[key][1] }}</span>
            <em v-if="store.counters[key]" class="nav-count">{{ store.counters[key] }}</em>
            <em v-if="key === 'board' && store.board.queue?.running" class="live" aria-label="Queue running"></em>
          </button>
        </template>
      </nav>

      <section v-if="recentSessions.length" class="sidebar-recent" aria-label="Recent conversations">
        <h2 class="nav-group">Recent conversations</h2>
        <button v-for="s in recentSessions" :key="s.id + s.mode" :data-page="s.mode === 'conclave' ? 'conclave' : 'chat'"
          :title="`${modeLabel(s.mode)} · ${titleOf(s)}`" :aria-label="`Open ${modeLabel(s.mode)}: ${titleOf(s)}`"
          :aria-current="store.view === 'chat' && session?.id === s.id && session.mode === s.mode ? 'true' : undefined"
          :disabled="changingPage || restoring || (store.busy && (session?.id !== s.id || session?.mode !== s.mode))"
          @click="closeMenu(); navigate(s.mode === 'conclave' ? 'conclave' : 'chat', s.id)">
          <Users v-if="s.mode === 'conclave'"/><MessageSquare v-else/><span>{{ titleOf(s) }}</span>
        </button>
      </section>
      <div class="side-bottom">
        <button class="settings-link" title="Settings" :class="{ active: inSettings }" :aria-current="inSettings ? 'page' : undefined" :disabled="home?.busy" @click="showSettings"><Settings2/><span>Settings</span></button>
        <button class="notice-history" title="Notifications" aria-label="Recent notifications" @click="closeMenu(); notifications.show()"><Bell/><span>Notifications</span></button>
        <button class="logs-link" title="Server logs" @click="closeMenu(); openLogs()"><SquareTerminal/><span>Server logs</span></button>
        <div class="connection" :title="connected ? 'Server connected' : 'Server offline'">
          <span :class="{ dot: true, on: connected }"></span>
          <span role="status">{{ connected ? 'Server connected' : 'Server offline' }}</span>
        </div>
      </div>
    </aside>

    <main class="main" :inert="menuOpen" :key="store.workspace?.id || 'home'">
      <header class="topbar">
        <div class="topbar-title">
          <div class="topbar-crumb">
            <button ref="menuButton" class="menu-open icon-btn" aria-controls="workspace-menu" :aria-expanded="menuOpen" aria-label="Open navigation" @click="menuOpen = true"><Menu/></button>
            <WorkspaceSwitcher v-if="store.workspace" ref="workspaceSwitcher" :records="workspaceRecords" @open="loadRecent" @select="switchRecentWorkspace" @all="openAllWorkspaces"/>
          </div>
          <div class="title-line" :class="{ 'has-session': store.view === 'chat' && session }">
            <h1>{{ globalConfigOpen ? 'Global settings' : !store.workspace ? 'Workspaces' : pageMap[activePage]?.[1] || 'Settings' }}</h1>
            <template v-if="store.view === 'chat' && session">
              <ChevronRight class="slash"/>
              <span class="session-title" :title="sessionTitle">
                <span>{{ sessionTitle }}</span>
              </span>
            </template>
          </div>
        </div>
        <div v-if="!store.workspace" class="topbar-controls">
          <template v-if="!globalConfigOpen && workspaceRecords.length">
            <button class="btn ghost" aria-label="Create folder" title="Create folder" :disabled="home?.busy" @click="home.showPicker(true)"><FolderPlus/><span>Create folder</span></button>
            <button class="btn primary" aria-label="Open folder" title="Open folder" :disabled="home?.busy" @click="home.showPicker(false)"><FolderOpen/><span>Open folder</span></button>
          </template>
        </div>
        <div class="topbar-controls" v-else-if="store.view === 'chat'">
          <button class="btn ghost history-trigger" aria-label="History" title="History" @click="historyPanel.show()"><History/><span>History</span></button>
          <button class="btn new-chat" :aria-label="newLabel(session?.mode)" :title="newLabel(session?.mode)" :disabled="store.busy || changingPage || restoring" @click="newSession()"><Plus/><span>{{ newLabel(session?.mode) }}</span></button>
        </div>
      </header>

      <div v-if="projectBinding?.status === 'needs_binding'" class="project-binding-banner" role="alert">
        <TriangleAlert/>
        <div>
          <b>Project history needs confirmation</b>
          <p>{{ projectBinding.message }}</p>
        </div>
        <button class="btn primary" @click="store.projectBindingOpen = true">Review projects</button>
      </div>
      <div v-if="staleResources.length" class="stale-banner" role="status">
        <TriangleAlert/>
        <span>Some data may be out of date: {{ staleResources.join(', ') }}.</span>
        <button class="btn small" @click="retryStaleResources">Refresh</button>
      </div>

      <div class="content">
        <ConfigView v-if="inSettings" ref="settings"/>
        <WorkspaceHome v-else-if="!store.workspace" ref="home" :records="workspaceRecords" :loading="recentLoading" :error="recentError"
          :filter="homeFilter.key" :heading="homeFilter.label" @refresh="loadRecent" @reset="homeFilter = homeFilters[0]"/>
        <ChatView v-else-if="store.view === 'chat'" :key="`${session?.id}:${session?.mode}`">
          <template #status>
            <ModelStatus v-if="effectiveModel.includes('/')" :workspace="store.workspace.id" :model="effectiveModel"/>
          </template>
          <template #default>
          <button class="model-btn" :disabled="store.busy" :aria-haspopup="isConclave ? undefined : 'dialog'" :title="isConclave ? 'Configure the team in Profiles' : 'Choose chat model'" @click="openModels">
            <Cpu/><span><b>{{ isConclave ? `Team settings · ${modelName || 'Choose model'}` : modelName || 'Choose model' }}</b></span><Settings2 v-if="isConclave"/><ChevronDown v-else/>
          </button>
          <EffortMenu v-if="!isConclave" :value="session?.effort || 'medium'" :disabled="store.busy"/>
          </template>
        </ChatView>
        <BoardView v-else-if="store.view === 'board'" />
        <QuestionsView v-else-if="store.view === 'questions'" />
        <UsageView v-else-if="store.view === 'usage'" />
        <AgentsView v-else-if="store.view === 'agents'" />
      </div>
    </main>

    <ChatHistory v-if="store.workspace" ref="historyPanel" />
    <ProjectBindingDialog v-if="store.workspace" :project-binding="projectBinding"/>
    <ServerLogsDialog v-if="store.logsOpen"/>

    <ModelPickerDialog v-if="store.workspace" ref="modelPicker" :current-model="effectiveModel"/>
  </div>
  </template>
  <Notifications ref="notifications"/>
</template>
