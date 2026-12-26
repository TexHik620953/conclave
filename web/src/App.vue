<script setup>
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Bot, ChartNoAxesColumn, Check, ChevronDown, ChevronRight, ChevronsUpDown, CircleHelp, Cpu, Folder, FolderOpen, GitBranch, History, Kanban, Menu, MessageSquare, Plus, Search, Settings2, SquareTerminal, TriangleAlert, Users, X } from '@lucide/vue'
import { readRoute, routePath } from './routes'
import { modeLabel, newLabel, titleOf } from './conversations'
import ChatHistory from './components/ChatHistory.vue'
import AppDialog from './components/AppDialog.vue'
import WorkspaceHome from './components/WorkspaceHome.vue'
import Mark from './components/Mark.vue'
import ModelStatus from './components/ModelStatus.vue'
import { api, connectGlobalEvents } from './api'
import {
  bindProject, closeWorkspace, newSession, openSession, openWorkspace, switchModel,
  openLogs, refreshBoard, retryStaleResources, store, switchEffort, toast,
} from './store'

const ChatView = defineAsyncComponent(() => import('./components/ChatView.vue'))
const BoardView = defineAsyncComponent(() => import('./components/BoardView.vue'))
const ConfigView = defineAsyncComponent(() => import('./components/ConfigView.vue'))
const QuestionsView = defineAsyncComponent(() => import('./components/QuestionsView.vue'))
const AgentsView = defineAsyncComponent(() => import('./components/AgentsView.vue'))
const UsageView = defineAsyncComponent(() => import('./components/UsageView.vue'))

const historyPanel = ref(null)
const workspaceRecords = ref([])
const recentError = ref('')
const recentLoading = ref(false)
const modelPicker = ref(null)
const modelSearchEl = ref(null)
const modelSearch = ref('')
const globalConfigOpen = ref(false)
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
const workspaceMenuOpen = ref(false)
const projectPill = ref(null)
const workspaceMenu = ref(null)
const narrow = window.matchMedia('(max-width: 1000px)')
function closeMenu() {
  if (!menuOpen.value) return
  menuOpen.value = false
  requestAnimationFrame(() => menuButton.value?.focus())
}
function closeWorkspaceMenu(restore = false) {
  if (!workspaceMenuOpen.value) return
  workspaceMenuOpen.value = false
  if (restore) nextTick(() => projectPill.value?.focus())
}
async function toggleWorkspaceMenu() {
  if (workspaceMenuOpen.value) {
    workspaceMenuOpen.value = false
    return
  }
  workspaceMenuOpen.value = true
  loadRecent()
  await nextTick()
  workspaceMenu.value?.querySelector('.project-option.active, .project-option')?.focus()
}
function onWorkspaceMenuFocusOut(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) closeWorkspaceMenu()
}
function onWorkspaceMenuKeydown(event) {
  if (event.key === 'Escape' && workspaceMenuOpen.value) {
    event.preventDefault()
    event.stopPropagation()
    closeWorkspaceMenu(true)
    return
  }
  if (!workspaceMenuOpen.value) return
  const options = [...(workspaceMenu.value?.querySelectorAll('.project-option') || [])]
  if (!options.length) return
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const index = options.indexOf(document.activeElement)
    const step = event.key === 'ArrowDown' ? 1 : -1
    options[(index + step + options.length) % options.length]?.focus()
  }
}
async function switchRecentWorkspace(event, ws) {
  if (event?.metaKey || event?.ctrlKey || event?.shiftKey || event?.altKey) return
  event?.preventDefault()
  const current = ws.id === store.workspace?.id || ws.path === store.workspace?.path
  closeWorkspaceMenu(current)
  closeMenu()
  if (current) return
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
function linkWorkspaceProject(projectId) { bindProject(projectId, false) }
function createWorkspaceProject() { bindProject('', true) }
const isConclave = computed(() => session.value?.mode === 'conclave')
const activePage = computed(() => store.view === 'chat' && isConclave.value ? 'conclave' : store.view)
const changingPage = ref(false)
const restoring = ref(false)
const ready = ref(false)
const slowLoad = ref(false)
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
  closeWorkspaceMenu()
  try {
    globalConfigOpen.value = route.global
    store.configTab = route.tab
    if (!route.workspace && !route.legacy) {
      closeWorkspace()
      if (!route.global) await loadRecent()
      return
    }
    const field = route.byId ? 'id' : 'slug'
    if (route.legacy || store.workspace?.[field] !== route.workspace) {
      if (!route.legacy && !await loadRecent()) throw new Error(recentError.value)
      const path = route.legacy || workspaceRecords.value.find(ws => ws[field] === route.workspace)?.path
      if (!path) throw new Error('Workspace not found. Open its folder to reconnect.')
      await openWorkspace(path, false)
    }
    const mode = ['build', 'conclave'].includes(route.mode) ? route.mode : ''
    if ((route.session && route.session !== session.value?.id) || (mode && mode !== session.value?.mode)) {
      if (!await openSession(route.session, mode)) return
    }
    store.view = route.view
    store.openTaskId = route.task
    store.openQuestionId = route.question
    store.boardFilter = route.filter
    store.boardRun = route.run
  } catch (e) {
    toast(e.message, 'error')
    closeWorkspace()
    if (route.legacy) await loadRecent()
  } finally {
    if (!ready.value) await fontsReady()
    navigating = false
    restoring.value = false
    ready.value = true
    if (restorePending) {
      restorePending = false
      restoreRoute()
    } else syncRoute(true)
  }
}
onBeforeUnmount(() => {
  clearTimeout(slowTimer)
  clearTimeout(recentTimer)
  narrow.removeEventListener('change', closeMenu)
  window.removeEventListener('popstate', restoreRoute)
  window.removeEventListener('conclave-command', onCommand)
  window.removeEventListener('conclave-config-warning', onConfigWarning)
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
watch(() => routePath(store, globalConfigOpen.value), (path, previous) => {
  closeMenu()
  closeWorkspaceMenu()
  if (!navigating) {
    const closing = /\/(board|questions)$/.test(path) && previous.startsWith(path + '/')
    if (closing && history.state?.parent === path) history.back()
    else syncRoute(closing)
  }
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

function syncRoute(replace = false) {
  const path = routePath(store, globalConfigOpen.value)
  if (path === location.pathname + location.search + location.hash) return
  if (replace) history.replaceState(null, '', path)
  else {
    const parent = location.pathname
    const detail = /\/(board|questions)$/.test(parent) && path.startsWith(parent + '/')
    history.pushState(detail ? { parent } : null, '', path)
  }
}
function switchWorkspace() {
  closeWorkspaceMenu()
  globalConfigOpen.value = false
  closeWorkspace()
  loadRecent()
}

function handleGlobalEvent(ev) {
  if (!ev || !ev.workspace_id) return
  if (store.workspace && ev.workspace_id === store.workspace.id) return
  const source = store.workspaceNames[ev.workspace_id] || ev.workspace_id
  const notify = (msg) => toast(msg, 'info', source)
  if (ev.type === 'question.created' || ev.type === 'question.escalated') notify('new question: ' + (ev.text || 'agent needs input'))
  else if (ev.type === 'board.changed' || ev.type === 'task.finished') notify(ev.text || 'task updated')
  else if (ev.type === 'run.phase_changed') { const p = ev.payload?.phase; if (p === 'completed' || p === 'failed') notify('run ' + p) }
  if (!store.workspace && !globalConfigOpen.value && !navigating && !recentTimer) {
    recentTimer = setTimeout(() => {
      recentTimer = null
      if (!store.workspace && !globalConfigOpen.value && !navigating) loadRecent()
    }, 500)
  }
}

let recentTimer
let recentVersion = 0
async function loadRecent() {
  const version = ++recentVersion
  recentLoading.value = true
  try {
    const data = await api.workspaces()
    if (version !== recentVersion) return false
    recentError.value = ''
    workspaceRecords.value = data.workspaces || []
    store.workspaceNames = Object.fromEntries(workspaceRecords.value.map(w => [w.id || w.path, w.name]))
    return true
  } catch (e) {
    if (version === recentVersion) recentError.value = e.message
    return false
  } finally { if (version === recentVersion) recentLoading.value = false }
}

function onCommand(ev) {
  const text = (ev.detail || '').trim()
  if (text === '/models') openModels()
  else if (text === '/board') store.view = 'board'
  else if (text === '/usage') store.view = 'usage'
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
  modelSearch.value = ''
  modelPicker.value.showModal()
  nextTick(() => modelSearchEl.value?.focus())
}
async function chooseModel(model) {
  modelPicker.value.close()
  await switchModel(model)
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
    <ConfigView />
  </div>

  <WorkspaceHome v-else-if="!store.workspace" :records="workspaceRecords" :loading="recentLoading" :error="recentError"
    @refresh="loadRecent" @settings="store.configTab = 'profiles'; globalConfigOpen = true"/>

  <div v-else class="app-shell" :data-mode="session?.mode || 'build'" :data-view="activePage" @keydown.esc="closeMenu">
    <div v-if="menuOpen" class="menu-shade" @click="closeMenu"></div>
    <aside id="workspace-menu" class="sidebar" :class="{ expanded: menuOpen }">
      <button ref="menuClose" class="menu-close icon-btn" aria-label="Close navigation" @click="closeMenu"><X/></button>
      <button class="brand brand-home" type="button" title="All workspaces" aria-label="All workspaces"
        @click="closeMenu(); switchWorkspace()"><Mark/>Conclave</button>
      <div class="project-switcher" @focusout="onWorkspaceMenuFocusOut" @keydown="onWorkspaceMenuKeydown">
        <button ref="projectPill" class="project-pill" type="button" :title="store.workspace.path"
          aria-haspopup="menu" :aria-expanded="workspaceMenuOpen" aria-label="Switch workspace" @click="toggleWorkspaceMenu">
          <Folder/><b>{{ store.workspace.project?.name }}</b><ChevronsUpDown/>
        </button>
        <div v-if="workspaceMenuOpen" ref="workspaceMenu" class="project-menu" role="menu" aria-label="Workspaces">
          <span class="project-menu-head">Workspaces</span>
          <button v-for="ws in workspaceRecords" :key="ws.id || ws.path" type="button" role="menuitem"
            :class="['project-option', { active: ws.id === store.workspace?.id || ws.path === store.workspace?.path }]"
            @click="switchRecentWorkspace($event, ws)">
            <Folder/><span><b>{{ ws.name }}</b><small>{{ ws.path }}</small></span>
            <Check v-if="ws.id === store.workspace?.id || ws.path === store.workspace?.path"/>
          </button>
          <div class="project-menu-foot">
            <button type="button" role="menuitem" class="project-option" @click="openAllWorkspaces">
              <FolderOpen/><span><b>All workspaces</b><small>Open the workspace picker</small></span>
            </button>
          </div>
        </div>
      </div>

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
        <div class="connection" role="status" aria-live="polite"><span :class="{ dot: true, on: store.connected }"></span>{{ store.connected ? 'Server connected' : 'Server offline' }}</div>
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
          <button class="btn ghost history-trigger" aria-label="History" title="History" @click="historyPanel.show()"><History/> History</button>
          <button class="btn new-chat" :disabled="store.busy || changingPage || restoring" @click="newSession()"><Plus/> {{ newLabel(session?.mode) }}</button>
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
    <AppDialog :open="store.projectBindingOpen" panel-class="binding-dialog" title-id="project-binding-title" fallback-focus=".project-binding-banner .btn" @close="store.projectBindingOpen = false">
      <header class="modal-head">
        <div>
          <span class="modal-eyebrow">Workspace moved or copied</span>
          <h3 id="project-binding-title">Link this folder to existing project data</h3>
          <p>Existing projects are never linked automatically. Choose the history that belongs to <code>{{ store.workspace.path }}</code>, or create a fresh project.</p>
        </div>
        <button type="button" class="modal-close" aria-label="Close project linking" @click="store.projectBindingOpen = false">×</button>
      </header>
      <div class="binding-body">
        <div v-if="!projectBinding?.candidates?.length" class="binding-empty">
          No stored projects were found in this database. You can start a new local project for this folder.
        </div>
        <article v-for="candidate in projectBinding?.candidates || []" :key="candidate.id" class="binding-candidate">
          <div class="binding-candidate-head">
            <div>
              <b>{{ candidate.name }}</b>
              <code>{{ candidate.key }}</code>
              <code class="binding-id">{{ candidate.id }}</code>
              <span class="binding-count">{{ candidate.task_count }} {{ candidate.task_count === 1 ? 'task' : 'tasks' }}</span>
            </div>
            <button class="btn primary" :disabled="store.projectBindingBusy" @click="linkWorkspaceProject(candidate.id)">
              {{ store.projectBindingBusy ? 'Linking…' : 'Link this folder' }}
            </button>
          </div>
          <dl>
            <div><dt>Current stored root</dt><dd><code>{{ candidate.root }}</code></dd></div>
            <div v-if="candidate.paths?.length > 1"><dt>Known paths</dt><dd><code v-for="path in candidate.paths" :key="path" class="binding-path">{{ path }}</code></dd></div>
            <div v-if="candidate.origins?.length"><dt><GitBranch/> Origins</dt><dd><code v-for="origin in candidate.origins" :key="origin" class="binding-path">{{ origin }}</code></dd></div>
            <div v-if="candidate.last_used_at"><dt>Last activity</dt><dd>{{ new Date(candidate.last_used_at).toLocaleString() }}</dd></div>
          </dl>
        </article>
      </div>
      <footer class="modal-footer">
        <span class="form-tip">Linking changes only the folder association; it keeps the project ID and all task history. Queues stay stopped until you start them.</span>
        <div>
          <button type="button" class="btn" :disabled="store.projectBindingBusy" @click="createWorkspaceProject">Start a new project here</button>
          <button type="button" class="btn ghost" @click="store.projectBindingOpen = false">Cancel</button>
        </div>
      </footer>
    </AppDialog>
    <AppDialog :open="store.logsOpen" panel-class="logs-modal" title-id="server-logs-title" fallback-focus=".logs-link" @close="store.logsOpen=false">
      <header><div><h3 id="server-logs-title">Server logs</h3><p class="muted">In-memory log of API and agent requests</p></div><button class="modal-close" aria-label="Close server logs" @click="store.logsOpen=false">×</button></header>
      <pre class="logs-content">{{ store.logs.length ? store.logs.join('\n') : 'No log entries yet.' }}</pre>
      <footer><button class="btn ghost" @click="store.logsOpen=false">Close</button></footer>
    </AppDialog>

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
