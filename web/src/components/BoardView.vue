<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, FileCheck, Info, Kanban, List, Pause, Play, Plus, Search, SearchX, SquareTerminal, TriangleAlert, UserRound, Users, X } from '@lucide/vue'
import { api } from '../api'
import { store, toast, refreshBoard, refreshState, conclaveAction, openSession, readSignal } from '../store'
import { useTaskLogs } from '../useTaskLogs'
import { useBoardDrag } from '../composables/useBoardDrag'
import { attemptLabel, canDrop, statusLabel } from '../boardFormat'
import BoardTaskMenu from './BoardTaskMenu.vue'
import AppSelect from './AppSelect.vue'
import AppDialog from './AppDialog.vue'
import BoardTaskFormDialog from './BoardTaskFormDialog.vue'
import BoardDeleteTaskDialog from './BoardDeleteTaskDialog.vue'
import BoardTaskDetailDialog from './BoardTaskDetailDialog.vue'

const columns = [
  ['backlog', 'Backlog', 'Manually created work; the AI queue does not claim it.'],
  ['ready', 'Ready', 'Available for the AI queue.'],
  ['in_progress', 'In Progress', 'Claimed by a worker or running in a git worktree.'],
  ['needs_planning', 'Needs Planning', 'Split into child tasks or waiting for planning.'],
  ['review', 'Review', 'Finished by a worker and waiting for review.'],
  ['blocked', 'Blocked', 'Waiting for a dependency, question or decision.'],
  ['done', 'Done', 'Accepted work.'],
]
const cancelledColumn = ['cancelled', 'Cancelled', 'Cancelled or superseded work, kept for history.']
const filterColumns = {
  active: columns.filter(([key]) => key !== 'done'),
  attention: columns.filter(([key]) => ['backlog', 'needs_planning', 'review', 'blocked'].includes(key)),
  done: columns.filter(([key]) => key === 'done'),
  cancelled: [cancelledColumn],
}
const search = ref('')
const searchQuery = computed(() => search.value.trim())
const searchActive = computed(() => !!searchQuery.value)
function clearSearch() { search.value = '' }
const lanes = ref(null)
const canScrollLeft = ref(false)
const canScrollRight = ref(false)
function measureLanes() {
  const el = lanes.value
  if (!el) return
  canScrollLeft.value = el.scrollLeft > 1
  canScrollRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
}
const laneObserver = new ResizeObserver(measureLanes)
watch(lanes, (el, previous) => {
  if (previous) laneObserver.unobserve(previous)
  if (el) { laneObserver.observe(el); measureLanes() }
})
function onDocumentPointerDown(event) {
  if (detailMoreOpen.value && !event.target.closest?.('.task-more')) detailMoreOpen.value = false
  if (!infoPinned.value) return
  if (event.target.closest?.('.status-help') || event.target.closest?.('.info-btn')) return
  infoPinned.value = false
}
onMounted(() => {
  window.addEventListener('resize', measureLanes)
  document.addEventListener('keydown', onEscape)
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('visibilitychange', onLogVisibility)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', measureLanes)
  document.removeEventListener('keydown', onEscape)
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('visibilitychange', onLogVisibility)
  laneObserver.disconnect()
})
function shiftLanes(direction) {
  const el = lanes.value
  if (!el || el.children.length < 2) return
  const starts = Array.from(el.children, lane => lane.offsetLeft - el.children[0].offsetLeft)
  const left = direction > 0
    ? starts.find(x => x > el.scrollLeft + 1) ?? el.scrollWidth
    : starts.reverse().find(x => x < el.scrollLeft - 1) ?? 0
  el.scrollTo({ left })
}
const infoPinned = ref(false)
const detail = ref(null)
const detailTab = ref('overview')
const selectedAttempt = ref('')
const liveLogs = computed(() => {
  const attempt = detail.value?.attempts?.find(item => item.id === selectedAttempt.value)
  return attempt?.status === 'running' && ['claimed', 'in_progress'].includes(detail.value?.task?.status)
})
const taskLogs = useTaskLogs({
  task: () => detail.value?.task,
  attempt: () => selectedAttempt.value,
  active: () => detailTab.value === 'logs' && liveLogs.value,
})
const logs = taskLogs.logs
// Keep the selected attempt across background board updates. Fetch one
// final snapshot when an active attempt ends, then stop polling.
watch([() => detailTab.value === 'logs' ? selectedAttempt.value : '', liveLogs], ([id, live], [previous]) => {
  if (id !== previous) taskLogs.reset()
  if (!id) return
  if (live) taskLogs.start()
  else {
    taskLogs.stop()
    taskLogs.load()
  }
})
const layout = ref(window.matchMedia('(max-width: 740px)').matches ? 'list' : 'kanban')
const detailMoreOpen = ref(false)
const deleteConfirmOpen = ref(false)
const queueBusy = ref(false)
const commentBusy = ref(false)
let detailRefreshTimer = null

const comment = ref('')
const allTasks = computed(() => store.board.tasks || [])
const scopedTasks = computed(() => {
  const run = store.boardRun
  if (!run) return allTasks.value
  return allTasks.value.filter(task => {
    const id = task.run_id || task.batch_id
    return run === 'manual' ? !id : id === run
  })
})
const bindingPending = computed(() => store.board.project_binding?.status === 'needs_binding')
function isAttention(task) {
  if (task.status === 'blocked') {
    const blockers = cardBlockers(task)
    return !!(task.failure_reason || task.failure_at) || !blockers.length || blockers.some(b => b.kind !== 'dependency')
  }
  return ['review', 'needs_planning'].includes(task.status) || (task.status === 'backlog' && !!(task.failure_reason || task.failure_at))
}
const filterCounts = computed(() => {
  const tasks = scopedTasks.value
  return {
    active: tasks.filter(t => !['done', 'cancelled'].includes(t.status)).length,
    attention: tasks.filter(isAttention).length,
    done: tasks.filter(t => t.status === 'done').length,
    cancelled: tasks.filter(t => t.status === 'cancelled').length,
  }
})
const effectiveFilter = computed(() => {
  if (['active', 'attention', 'done', 'cancelled'].includes(store.boardFilter)) return store.boardFilter
  if (filterCounts.value.active > 0) return 'active'
  if (filterCounts.value.done > 0) return 'done'
  if (filterCounts.value.cancelled > 0) return 'cancelled'
  return 'active'
})
const filterChips = computed(() => [
  { key: 'active', label: 'Open', count: filterCounts.value.active },
  { key: 'attention', label: 'Needs attention', count: filterCounts.value.attention },
  { key: 'done', label: 'Done', count: filterCounts.value.done },
  { key: 'cancelled', label: 'Cancelled', count: filterCounts.value.cancelled },
].filter(item => item.count || item.key === 'active' || item.key === effectiveFilter.value))
function setFilter(key) {
  store.boardFilter = key
}
const runFilter = computed({
  get: () => store.boardRun || '',
  set: value => { store.boardRun = value; store.boardFilter = '' },
})
const runOptions = computed(() => {
  const options = new Map([['', 'All runs'], ['manual', 'Manual tasks']])
  for (const run of store.board.team_runs || []) {
    if (run.id) options.set(run.id, run.title || run.id)
  }
  if (store.conclave?.run?.id) {
    const id = store.conclave.run.id
    if (!options.has(id)) options.set(id, store.state?.session?.title || id)
  }
  for (const task of allTasks.value) {
    const id = task.run_id || task.batch_id
    if (id && !options.has(id)) options.set(id, `Run ${id}`)
  }
  return [...options].map(([value, label]) => ({ value, label }))
})
const filteredTasks = computed(() => {
  const filter = effectiveFilter.value
  const q = searchQuery.value.toLowerCase()
  return scopedTasks.value.filter(t => {
    if (filter === 'active' && ['done', 'cancelled'].includes(t.status)) return false
    if (filter === 'attention' && !isAttention(t)) return false
    if (filter === 'done' && t.status !== 'done') return false
    if (filter === 'cancelled' && t.status !== 'cancelled') return false
    if (q && ![t.id, t.title, t.description, t.component, t.assignee, t.worker_id, t.created_by, t.replaced_by_task_id, t.replaces_task_id, ...(t.labels || [])].join(' ').toLowerCase().includes(q)) return false
    return true
  })
})
// Keep the main queue stages stable for drag and drop. Exceptional states
// only need a lane when there is work in them.
const visibleColumns = computed(() => filterColumns[effectiveFilter.value].filter(([key]) =>
  tasksFor(key).length || (effectiveFilter.value === 'active' && !searchActive.value && ['backlog','ready','in_progress'].includes(key))))
const laneWidths = computed(() => visibleColumns.value.map(([key]) =>
  tasksFor(key).length ? 'minmax(248px, 1fr)' : `minmax(${key === 'in_progress' ? 148 : 140}px, 0.6fr)`
).join(' '))
const listTasks = computed(() => [...filteredTasks.value].sort((a, b) => Number(isAttention(b)) - Number(isAttention(a)) ||
  Number(b.status === 'ready') - Number(a.status === 'ready') || b.priority - a.priority || (b.updated_at || '').localeCompare(a.updated_at || '')))
watch([filteredTasks, () => store.board.tasks, visibleColumns, layout], () => nextTick(measureLanes))
function tasksFor(status) {
  if (status === 'in_progress') {
    return filteredTasks.value.filter(t => t.status === 'in_progress' || t.status === 'claimed')
  }
  return filteredTasks.value.filter(t => t.status === status)
}
let detailVersion = 0
let initialTab = 'overview'
watch(() => store.openTaskId, id => {
  detail.value = null
  detailTab.value = initialTab
  initialTab = 'overview'
  selectedAttempt.value = ''
  comment.value = ''
  detailMoreOpen.value = false
  deleteConfirmOpen.value = false
  if (id) loadDetail(id)
}, { immediate: true })
watch(() => store.board, () => {
  if (!store.openTaskId || !detail.value) return
  clearTimeout(detailRefreshTimer)
  detailRefreshTimer = setTimeout(() => { if (store.openTaskId) loadDetail(store.openTaskId, true) }, 120)
})
const formRef = ref(null)
function openNew() { formRef.value?.openNew() }
function showCreatedTask() {
  clearSearch()
  store.boardRun = ''
  setFilter('active')
}
function openEdit(task) { formRef.value?.openEdit(task) }
function refreshOpenDetail() {
  if (store.openTaskId && detail.value?.task?.id === store.openTaskId) loadDetail(store.openTaskId, true)
}
async function move(task, status) {
  if (!task || task.status === status) return
  if (status === 'in_progress' && task.status === 'ready') {
    toast('Use Start queue to let a worker claim this task', 'error')
    return
  }
  try {
    await api.transition(store.workspace.id, task.id, status, task.revision)
    await refreshBoard()
    if (store.openTaskId === task.id) await loadDetail(task.id, true)
    toast(`${task.id} → ${statusLabel(status)}`, 'success')
  } catch (e) {
    if (e.status === 409) {
      await refreshBoard().catch(() => {})
      if (store.openTaskId === task.id) await loadDetail(task.id, true)
      toast('Task changed on the server. The board was refreshed; review it and try again.', 'error')
    } else {
      toast(e.message, 'error')
    }
  }
}
const drag = useBoardDrag({ move })
const { draggedTask, dragOverStatus, suppressClick, dragStart, dragEnd, dragOver, drop } = drag
// Offer hidden destinations over the filters so the lanes stay put during drag.
const extraTargets = computed(() => draggedTask.value ? filterColumns.active.filter(([key]) =>
  canDrop(draggedTask.value, key) && !visibleColumns.value.some(([lane]) => lane === key)) : [])
const otherRuns = computed(() => (store.board.team_runs || []).filter(r =>
  r.id !== store.conclave?.run?.id && (!store.boardRun || store.boardRun === r.id)))
async function openTeam(id) {
  if (await openSession(id, 'conclave')) store.view = 'chat'
}
async function approvePlan() {
  if (await conclaveAction('approve')) await refreshBoard()
}
function askDelete() {
  if (isActiveStatus.value) {
    toast('Pause or stop running work before deleting this task', 'error')
    return
  }
  detailMoreOpen.value = false
  deleteConfirmOpen.value = true
}
async function confirmDelete() {
  const task = detailTask.value
  if (!task) return
  deleteConfirmOpen.value = false
  try {
    await api.deleteTask(store.workspace.id, task.id)
    toast(`${task.id} deleted`, 'success')
    closeDetail()
    await refreshBoard()
  } catch (e) { toast(e.message, 'error') }
}
function openBlocker(blocker) {
  if (!blocker) return
  if (blocker.kind === 'question') {
    store.openQuestionId = blocker.ref_id
    store.view = 'questions'
    return
  }
  openRelatedTask(blocker.ref_id)
}
function openRelatedTask(taskId) {
  if (!taskId) return
  store.view = 'board'
  if (store.openTaskId === taskId) {
    loadDetail(taskId, true)
    return
  }
  store.openTaskId = taskId
}
function openDetail(task, tab = 'overview') {
  if (suppressClick.value) return
  if (store.openTaskId === task.id) return loadDetail(task.id, true)
  initialTab = tab
  store.openTaskId = task.id
}
async function loadDetail(id, keepTab = false) {
  const version = ++detailVersion
  try {
    const data = await api.taskDetail(store.workspace.id, id, { signal: readSignal() })
    if (version !== detailVersion || store.openTaskId !== id) return
    detail.value = data
    const attempts = data.attempts || []
    if (!keepTab || !attempts.some(a => a.id === selectedAttempt.value)) {
      selectedAttempt.value = attempts.at(-1)?.id || ''
    }
  } catch (e) {
    if (version !== detailVersion || store.openTaskId !== id) return
    toast(e.message, 'error')
    closeDetail()
  }
}
function onLogVisibility() {
  if (!liveLogs.value || detailTab.value !== 'logs') return
  if (document.hidden) { taskLogs.stop(); return }
  taskLogs.start()
}
function closeDetail() {
  detailMoreOpen.value = false
  deleteConfirmOpen.value = false
  store.openTaskId = ''
}
function onEscape(event) {
  if (event.key !== 'Escape') return
  if (infoPinned.value) { infoPinned.value = false; event.stopPropagation() }
}
onBeforeUnmount(() => {
  detailVersion++
  taskLogs.stop()
  clearTimeout(detailRefreshTimer)
  drag.dispose()
})
async function sendComment() {
  const taskId = detail.value?.task?.id
  if (!taskId || !comment.value.trim() || commentBusy.value) return
  commentBusy.value = true
  try {
    await api.comment(store.workspace.id, taskId, comment.value)
    comment.value = ''
    if (store.openTaskId === taskId) await loadDetail(taskId, true)
  } catch (e) { toast(e.message, 'error') }
  finally { commentBusy.value = false }
}
const queueConfirm = ref(false)
const queueState = computed(() => store.board.queue || {})
const pausedRun = computed(() => !queueState.value.running && store.conclave?.run?.phase === 'paused')
const hiddenReady = computed(() => stats.value.ready - tasksFor('ready').length)
const queueAction = computed(() => queueState.value.running ? 'pause' : pausedRun.value ? 'resume' : 'start')
watch([queueAction, () => store.conclave?.run?.id], () => { queueConfirm.value = false })
async function queue(confirmed = false) {
  if (queueBusy.value || store.pendingTeamAction) return
  const action = queueAction.value
  const needsConfirmation = action === 'pause' ? queueState.value.active :
    action === 'resume' || hiddenReady.value || store.boardRun || !stats.value.ready
  if (!confirmed && needsConfirmation) {
    queueConfirm.value = true
    return
  }
  queueConfirm.value = false
  if (action === 'resume') {
    if (await conclaveAction('resume')) await refreshBoard()
    return
  }
  queueBusy.value = true
  try {
    await api.queue(store.workspace.id, action)
    await refreshBoard()
    await refreshState(false)
    toast(action === 'start' ? 'Queue started' : 'Queue paused', 'success')
  } catch (e) { toast(e.message, 'error') }
  finally { queueBusy.value = false }
}
const detailTask = computed(() => detail.value?.task)
const isActiveStatus = computed(() => ['claimed', 'in_progress'].includes(detailTask.value?.status))
function cardBlockers(task) {
  return (task?.blockers || []).filter(b => !b.resolved_at)
}
function replacedByFor(task) {
  if (!task?.id) return []
  return allTasks.value.filter(t => t.replaces_task_id === task.id)
}
const stats = computed(() => ({
  total: scopedTasks.value.length,
  ready: allTasks.value.filter(t => t.status === 'ready').length,
  searchMatches: filteredTasks.value.length,
}))
const queueLabel = computed(() => ({ pause: 'Pause queue', resume: 'Resume run', start: 'Start queue' })[queueAction.value])
const queueTitle = computed(() => queueState.value.running ? 'Queue running' : pausedRun.value ? 'Team run paused' : 'Queue stopped')
const queueHint = computed(() => {
  if (pausedRun.value) return 'Resume the current Team plan'
  if (queueState.value.running && queueState.value.active) return `${queueState.value.active} working · ${stats.value.ready} ready in project`
  if (stats.value.ready) return `${stats.value.ready} ready in project${hiddenReady.value ? ` · ${hiddenReady.value} hidden` : ''}`
  return queueState.value.running ? 'Waiting for Ready tasks' : 'No Ready tasks'
})
const queueExplanation = computed(() => {
  if (queueState.value.running) return 'Pausing stops the queue across this project and can interrupt work in progress.'
  if (pausedRun.value) return 'This resumes the paused Team run for the current conversation, regardless of board filters.'
  if (!stats.value.ready) return 'No tasks are ready. The queue will automatically claim eligible tasks when they move to Ready.'
  return `The queue can claim Ready tasks across this project. ${hiddenReady.value} of ${stats.value.ready} are hidden by your current filters.`
})
const blockersFor = task => cardBlockers(task).filter(b => b.kind === 'dependency')
const questionsFor = task => cardBlockers(task).filter(b => b.kind === 'question')
const attentionReason = task => cardBlockers(task).find(b => !['question','dependency'].includes(b.kind))?.reason ||
  (task.status === 'blocked' && !cardBlockers(task).length && !task.failure_reason ? 'Open task to review the block' : '')
const emptyStage = { backlog: 'Tasks saved for later', ready: 'Move a task here to queue it', in_progress: 'No tasks in progress here' }
</script>

<template>
  <section class="board-shell">
    <header v-if="!bindingPending && store.board.project" class="board-head">
      <div class="board-title-block">
        <div class="board-title-row">
          <h2 id="board-title" tabindex="-1" :class="{ running: queueState.running }">{{ queueTitle }}</h2>
          <div class="info-anchor">
            <button class="info-btn" :class="{ active: infoPinned }" title="How statuses work" aria-label="How statuses work" :aria-expanded="infoPinned" @click="infoPinned = !infoPinned"><Info/></button>
            <aside v-if="infoPinned" class="status-help" role="dialog" aria-label="How task statuses work">
              <header>
                <b>How task statuses work</b>
                <button aria-label="Close status help" @click="infoPinned = false">×</button>
              </header>
              <div class="status-help-list">
                <div><span class="status-dot backlog"></span><b>Backlog</b><p>An idea or manually created task. The AI queue does not see or claim it.</p></div>
                <div><span class="status-dot ready"></span><b>Ready</b><p>The task is allowed to run. The queue can claim it when complexity, labels and a worker slot match.</p></div>
                <div><span class="status-dot active"></span><b>In Progress</b><p>A worker claimed the task or is working in its own git worktree. Branch and commit appear here.</p></div>
                <div><span class="status-dot planning"></span><b>Needs Planning</b><p>The task was split into child tasks. Review the children, then requeue, close or park the parent.</p></div>
                <div><span class="status-dot review"></span><b>Review</b><p>The worker finished and left a commit and report. Inspect the diff and tests, then approve or return to Ready.</p></div>
                <div><span class="status-dot blocked"></span><b>Blocked</b><p>The task waits for a person or an external decision: question, dependency or conflict. The queue ignores it.</p></div>
                <div><span class="status-dot done"></span><b>Done</b><p>The result is accepted. The task branch can be merged into the working tree.</p></div>
                <div><span class="status-dot cancelled"></span><b>Cancelled</b><p>The task was cancelled or replaced. Its history stays available.</p></div>
              </div>
              <footer>
                <span><b>Complexity</b> selects the worker tier.</span>
                <span><b>Priority</b> controls queue order.</span>
                <span>The queue claims only <b>Ready</b> tasks.</span>
              </footer>
            </aside>
          </div>
        </div>
        <div class="board-stats" role="status">
          {{ queueHint }}
        </div>
      </div>
      <div class="board-actions">
        <button class="btn ghost queue-btn" :class="{ running: queueState.running }" :disabled="queueBusy || !!store.pendingTeamAction" :title="queueExplanation" :aria-label="queueLabel" @click="queue()">
          <component :is="queueState.running ? Pause : Play"/>
          <span class="queue-label">{{ queueLabel }}</span><span class="queue-compact">{{ queueLabel.split(' ')[0] }}</span>
        </button>
        <button class="btn primary" @click="openNew"><Plus/>New task</button>
      </div>
      <div v-if="queueState.running && (queueState.last_error || queueState.waiting)" class="queue-reason" role="status">
        <TriangleAlert/>{{ queueState.last_error || queueState.waiting }}
      </div>
      <div v-if="allTasks.length" class="board-filters">
        <div class="filter-group" role="group" aria-label="Task status">
          <button v-for="chip in filterChips" :key="chip.key" type="button" :class="['filter-chip', chip.key, { selected: effectiveFilter === chip.key }]" :aria-pressed="effectiveFilter === chip.key" @click="setFilter(chip.key)">
            {{ chip.label }} <b>{{ chip.key === effectiveFilter && searchActive ? `${stats.searchMatches}/${chip.count}` : chip.count }}</b>
          </button>
        </div>
        <div class="board-search">
          <Search/>
          <input v-model="search" class="search" aria-label="Search tasks" placeholder="Search" @keydown.esc.stop="clearSearch" />
          <button v-if="search" class="search-clear" aria-label="Clear search" @click="clearSearch"><X/></button>
        </div>
        <AppSelect v-if="runOptions.length > 2 || runFilter" v-model="runFilter" :options="runOptions" aria-label="Filter by run" />
        <div class="view-toggle" role="group" aria-label="Board layout">
          <button type="button" :class="{ active: layout === 'kanban' }" :aria-pressed="layout === 'kanban'" aria-label="Kanban view" title="Kanban" @click="layout = 'kanban'"><Kanban/></button>
          <button type="button" :class="{ active: layout === 'list' }" :aria-pressed="layout === 'list'" aria-label="List view" title="List · needs attention first" @click="layout = 'list'"><List/></button>
        </div>
        <div class="lane-controls" v-if="layout === 'kanban' && (canScrollLeft || canScrollRight)">
          <button class="icon-btn" aria-label="Previous column" :disabled="!canScrollLeft" @click="shiftLanes(-1)"><ChevronLeft/></button>
          <button class="icon-btn" aria-label="Next column" :disabled="!canScrollRight" @click="shiftLanes(1)"><ChevronRight/></button>
        </div>
        <div v-if="extraTargets.length" class="extra-targets">
          <span v-for="[key, label] in extraTargets" :key="key" :class="{ over: dragOverStatus === key }"
            @dragover="dragOver(key, $event)" @dragleave="dragOverStatus = ''" @drop="drop(key, $event)">{{ label }}</span>
        </div>
      </div>
    </header>

    <button v-for="run in otherRuns" :key="run.id" class="board-team-link" :disabled="store.busy" :title="run.title" @click="openTeam(run.session_id)">
      <Users/><span class="board-team-title">{{ run.title || run.id }}</span>
      <span class="board-team-phase">{{ run.phase.replaceAll('_', ' ') }}</span>
      <span class="board-team-action">Open team session</span><ChevronRight/>
    </button>
    <div v-if="store.conclave?.pending_plan && store.conclave?.run?.phase === 'awaiting_approval'" class="plan-approval-banner">
      <div>
        <b>Team plan awaiting approval · {{ store.conclave.pending_plan.goal }}</b>
        <p>{{ store.conclave.pending_plan.tasks?.length || 0 }} tasks are in Backlog as a draft. Approve the plan to move them to Ready and start workers.</p>
      </div>
      <button class="btn primary" :disabled="!!store.pendingTeamAction || store.busy || store.conclave?.busy" @click="approvePlan">{{ store.pendingTeamAction?.action === 'approve' ? 'Approving…' : (store.busy || store.conclave?.busy) ? 'Coordinator is finishing…' : 'Approve & start' }}</button>
    </div>

    <div v-if="bindingPending" class="board-empty">
      <div class="empty-mark"><TriangleAlert/></div>
      <h3>Project history needs confirmation</h3>
      <p>{{ store.board.project_binding.message }}</p>
      <div class="board-empty-actions">
        <button class="btn primary" @click="store.projectBindingOpen = true">Review projects</button>
      </div>
    </div>

    <div v-else-if="!store.board.project" class="board-empty board-loading" role="status">
      <span class="spinner"></span>
      <p>Loading board…</p>
    </div>

    <div v-else-if="!allTasks.length" class="board-empty">
      <div class="empty-mark"><Kanban/></div>
      <h3>No tasks yet</h3>
      <p>Choose New task to save work in Backlog or make it Ready for the queue. You can also plan a batch of tasks in Team.</p>
    </div>

    <div v-else-if="!stats.total" class="board-empty">
      <h3>No tasks in this run filter</h3>
      <button class="btn" @click="runFilter = ''">Show all runs</button>
    </div>

    <div v-else-if="searchActive && !stats.searchMatches" class="board-empty">
      <div class="empty-mark"><SearchX/></div>
      <h3>No tasks match “{{ searchQuery }}”</h3>
      <p>Try another title, ID, component, worker or label.</p>
      <button class="btn" @click="clearSearch"><X/> Clear search</button>
    </div>

    <div v-else-if="!filteredTasks.length" class="board-empty">
      <h3>{{ effectiveFilter === 'attention' ? 'Nothing needs your attention' : 'No tasks in this view' }}</h3>
      <button class="btn" @click="setFilter('')">Show available tasks</button>
    </div>
    <template v-else>
      <div v-if="layout === 'kanban'" ref="lanes" class="board-columns" :style="{ '--column-count': visibleColumns.length, '--lanes': laneWidths }" :class="{ dragging: !!draggedTask }" @scroll="measureLanes" @pointerdown="suppressClick = false">
        <div v-for="[key, label, hint] in visibleColumns" :key="key" :class="['board-column', key, { 'drag-over': dragOverStatus === key, 'drop-target': draggedTask && canDrop(draggedTask, key), 'drop-blocked': draggedTask && !canDrop(draggedTask, key) }]" @dragover="dragOver(key, $event)" @dragleave.self="dragOverStatus = ''" @drop="drop(key, $event)">
          <div class="column-head" :title="hint">
            <span>{{ label }}</span>
            <span v-if="draggedTask && canDrop(draggedTask, key)" class="drop-hint">Drop</span>
            <span class="count">{{ tasksFor(key).length }}</span>
          </div>
          <div class="column-body">
            <article v-for="task in tasksFor(key)" :key="task.id" :data-task-id="task.id" class="task-card" :class="{ dragging: draggedTask?.id === task.id }" draggable="true" @dragstart="dragStart(task, $event)" @dragend="dragEnd" @click="openDetail(task)">
              <div class="task-top">
                <span class="task-id">{{ task.id }}</span>
                <span v-if="task.kind === 'research'" class="chip research">Research</span>
                <BoardTaskMenu :task="task" @move="move"/>
              </div>
              <h3><button :aria-label="task.id + ': ' + task.title" class="task-open">{{ task.title }}</button></h3>
              <p v-if="task.failure_at || task.failure_reason" class="card-failure">{{ task.failure_reason || 'Last attempt failed' }}</p>
              <p v-if="attentionReason(task)" class="card-summary">{{ attentionReason(task) }}</p>
              <div v-if="task.cancel_reason || task.replaces_task_id || replacedByFor(task).length" class="task-links-note">
                <span v-if="task.replaces_task_id">Replaces <button class="link-btn" @click.stop="openRelatedTask(task.replaces_task_id)">{{ task.replaces_task_id }}</button></span>
                <span v-for="next in replacedByFor(task)" :key="next.id">Replaced by <button class="link-btn" @click.stop="openRelatedTask(next.id)">{{ next.id }}</button></span>
                <span v-if="task.status === 'cancelled' && task.cancel_reason" class="cancel-note">Cancelled: {{ task.cancel_reason }}</span>
              </div>
              <div v-if="blockersFor(task).length" class="dependencies">
                Waiting for
                <button v-for="b in blockersFor(task)" :key="b.ref_id" :title="b.reason" @click.stop="openBlocker(b)">{{ b.ref_id }}</button>
              </div>
              <button v-for="b in questionsFor(task)" :key="b.ref_id" class="task-question" :title="b.reason" @click.stop="openBlocker(b)">Open question</button>
              <div class="task-bottom">
                <span class="task-owner" :title="task.assignee || task.worker_id || 'Unassigned'"><UserRound/><span>{{ task.assignee || task.worker_id || 'Unassigned' }}</span></span>
                <button v-if="task.attempts" class="attempt-chip" :aria-label="`Execution logs for ${task.id}`" @click.stop="openDetail(task, 'logs')"><SquareTerminal/>{{ attemptLabel(task.attempts) }}</button>
              </div>
              <button v-if="['review', 'done'].includes(task.status) && (task.commit || task.attempts)" class="card-result" @click.stop="openDetail(task, 'result')">
                <FileCheck/>{{ task.status === 'review' ? 'Review result' : 'View result' }}
                <span v-if="['passed', 'failed'].includes(task.verify_status)" :class="['verify-state', task.verify_status]">Checks {{ task.verify_status }}</span>
              </button>
            </article>
            <div v-if="!tasksFor(key).length" class="column-placeholder">{{ emptyStage[key] }}</div>
          </div>
        </div>
      </div>
      <div v-else class="board-list" role="group" aria-label="Tasks as list">
        <button v-for="task in listTasks" :key="task.id" type="button" class="board-list-row" :data-task-id="task.id" @click="openDetail(task)">
          <span class="task-id">{{ task.id }}</span>
          <span class="list-title">{{ task.title }}</span>
          <span :class="['status-pill', task.status]">{{ statusLabel(task.status) }}</span>
          <span class="list-meta">{{ task.assignee || task.worker_id || 'Unassigned' }}<template v-if="task.attempts"> · {{ attemptLabel(task.attempts) }}</template><template v-if="task.verify_status"> · {{ statusLabel(task.verify_status) }}</template></span>
          <span v-if="task.failure_reason" class="list-blockers card-failure">{{ task.failure_reason }}</span>
          <span v-if="questionsFor(task).length" class="list-blockers task-question">Answer pending question</span>
          <span v-else-if="attentionReason(task)" class="list-blockers">{{ attentionReason(task) }}</span>
          <span v-if="blockersFor(task).length" class="list-blockers">Waiting for {{ blockersFor(task).map(b => b.ref_id).join(', ') }}</span>
        </button>
      </div>
    </template>


    <AppDialog :open="queueConfirm" panel-class="confirm-dialog" title-id="queue-confirm-title" fallback-focus="#board-title" @close="queueConfirm = false">
      <header class="modal-head"><div>
        <h3 id="queue-confirm-title">{{ queueLabel }}?</h3>
        <p>{{ queueExplanation }}</p>
      </div></header>
      <footer class="modal-footer"><div>
        <button class="btn ghost" @click="queueConfirm = false">Cancel</button>
        <button class="btn primary" @click="queue(true)">{{ queueLabel }}</button>
      </div></footer>
    </AppDialog>
    <BoardTaskFormDialog ref="formRef" @created="showCreatedTask" @refresh-detail="refreshOpenDetail"/>

    <BoardTaskDetailDialog
      :detail="detail"
      :detail-tab="detailTab"
      :selected-attempt="selectedAttempt"
      :logs="logs"
      :live-logs="liveLogs"
      :comment="comment"
      :comment-busy="commentBusy"
      :detail-more-open="detailMoreOpen"
      @update:selected-attempt="selectedAttempt = $event"
      @update:comment="comment = $event"
      @update:detail-more-open="detailMoreOpen = $event"
      @close="closeDetail"
      @tab="detailTab = $event"
      @comment="sendComment"
      @move="move"
      @edit="openEdit"
      @blocker="openBlocker"
      @related="openRelatedTask"
      @delete="askDelete"
    />
    <BoardDeleteTaskDialog :open="deleteConfirmOpen" :task="detailTask" @close="deleteConfirmOpen = false" @confirm="confirmDelete"/>
  </section>
</template>
