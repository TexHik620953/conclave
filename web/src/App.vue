<script setup>
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Bell, Bot, ChartNoAxesColumn, ChevronDown, ChevronRight, CircleHelp, Cpu, History, Kanban, Menu, MessageSquare, Plus, Settings2, SquareTerminal, TriangleAlert, Users, X } from '@lucide/vue'
import { modeLabel, newLabel, titleOf } from './conversations'
import ChatHistory from './components/ChatHistory.vue'
import AppDialog from './components/AppDialog.vue'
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
const canLeaveSettings = () => settings.value?.canLeave() ?? true
const globalConfigOpen = ref(false)
const { workspaceRecords, recentError, recentLoading, loadRecent, scheduleReload, dispose: disposeRecents } = useRecentWorkspaces()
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


async function navigate(key) {
  if (settings.value && !await canLeaveSettings()) return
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
onMounted(() => {
  narrow.addEventListener('change', closeMenu)
  window.addEventListener('conclave-command', onCommand)
  window.addEventListener('conclave-config-warning', onConfigWarning)
  store.globalDisconnect = globalEvents.connect()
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
  globalConfigOpen.value = false
  closeWorkspace()
  loadRecent()
}

function onCommand(ev) {
  const text = (ev.detail || '').trim()
  if (text === '/models') openModels()
  else if (text === '/board') store.view = 'board'
  else if (text === '/usage') {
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
  <div v-if="globalConfigOpen" class="global-config-page">
    <header class="global-config-head">
      <div class="global-config-inner">
        <button class="global-config-back" @click="switchWorkspace">← Workspaces</button>
        <span class="global-config-sep">/</span>
        <span class="global-config-title"><Settings2/> Settings</span>
      </div>
    </header>
    <ConfigView ref="settings" />
  </div>

  <WorkspaceHome v-else-if="!store.workspace" :records="workspaceRecords" :loading="recentLoading" :error="recentError"
    @refresh="loadRecent" @settings="store.configTab = 'profiles'; globalConfigOpen = true"/>

  <div v-else class="app-shell" :data-mode="session?.mode || 'build'" :data-view="activePage" @keydown.esc="closeMenu">
    <div v-if="menuOpen" class="menu-shade" @click="closeMenu"></div>
    <aside id="workspace-menu" class="sidebar" :class="{ expanded: menuOpen }">
      <button ref="menuClose" class="menu-close icon-btn" aria-label="Close navigation" @click="closeMenu"><X/></button>
      <button class="brand brand-home" type="button" title="All workspaces" aria-label="All workspaces"
        @click="closeMenu(); switchWorkspace()"><Mark/>Conclave</button>
      <WorkspaceSwitcher ref="workspaceSwitcher" :records="workspaceRecords" @open="loadRecent" @select="switchRecentWorkspace" @all="openAllWorkspaces"/>

      <nav class="nav" aria-label="Workspace" @click="closeMenu">
        <template v-for="[group, keys] in groups" :key="group">
          <span class="nav-group">{{ group }}</span>
          <button v-for="key in keys" :key="key" :class="{ active: activePage === key }" :aria-current="activePage === key ? 'page' : undefined" :disabled="changingPage || restoring" @click="navigate(key)">
            <component :is="pageMap[key][2]"/>{{ pageMap[key][1] }}
            <em v-if="store.counters[key]" class="nav-count">{{ store.counters[key] }}</em>
            <em v-if="key === 'board' && store.board.queue?.running" class="live" aria-label="Queue running"></em>
          </button>
        </template>
      </nav>

      <div class="side-bottom">
        <button class="settings-link" :class="{ active: store.view === 'config' }" :aria-current="store.view === 'config' ? 'page' : undefined" @click="closeMenu(); store.view = 'config'"><Settings2/> Settings</button>
        <button class="logs-link" @click="closeMenu(); openLogs()"><SquareTerminal/> Server logs</button>
        <div class="connection">
          <span :class="{ dot: true, on: store.connected }"></span>
          <span role="status">{{ store.connected ? 'Server connected' : 'Server offline' }}</span>
          <button class="notice-history" title="Recent notifications" aria-label="Recent notifications" @click="closeMenu(); notifications.show()"><Bell/></button>
        </div>
      </div>
    </aside>

    <main class="main" :inert="menuOpen" :key="store.workspace.id">
      <header class="topbar">
        <div class="topbar-title">
          <div class="topbar-crumb">
            <button ref="menuButton" class="menu-open icon-btn" aria-controls="workspace-menu" :aria-expanded="menuOpen" aria-label="Open navigation" @click="menuOpen = true"><Menu/></button>
            <span class="workspace-name" :title="store.workspace.path">{{ store.workspace.project?.name }}</span>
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
        <ChatView v-if="store.view === 'chat'" :key="`${session?.id}:${session?.mode}`">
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
        <ConfigView ref="settings" v-else />
      </div>
    </main>

    <ChatHistory ref="historyPanel" />
    <ProjectBindingDialog :project-binding="projectBinding"/>
    <ServerLogsDialog v-if="store.logsOpen"/>

    <ModelPickerDialog ref="modelPicker" :current-model="effectiveModel"/>
  </div>
  </template>
  <Notifications ref="notifications"/>
</template>
