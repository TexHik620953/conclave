<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, GitBranch, Info, Kanban, List, MessageSquare, MoreHorizontal, Pause, Play, Plus, Search, SearchX, TriangleAlert, UserRound, X } from '@lucide/vue'
import { api } from '../api'
import { highlight } from '../highlight'
import { store, toast, refreshBoard, refreshState, conclaveAction, openSession, readSignal } from '../store'
import { modeLabel, titleOf } from '../conversations'
import AppSelect from './AppSelect.vue'
import AppDialog from './AppDialog.vue'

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
function taskTransitions(task) {
  return Array.isArray(task?.allowed_transitions) ? task.allowed_transitions : []
}
function canDrop(task, key) {
  if (!task || key === 'in_progress') return false
  return taskTransitions(task).includes(key)
}
function transitionLabel(task, target) {
  if (target === 'backlog') return 'Move to Backlog'
  if (target === 'ready') {
    if (task?.status === 'done' || task?.status === 'cancelled') return 'Reopen'
    if (task?.status === 'blocked') return 'Retry'
    if (task?.status === 'review') return 'Reject result'
    return 'Move to Ready'
  }
  if (target === 'blocked') return 'Block task'
  if (target === 'done') return task?.status === 'review' ? 'Approve result' : 'Mark Done'
  if (target === 'review') return 'Move to Review'
  if (target === 'needs_planning') return 'Needs Planning'
  if (target === 'cancelled') return 'Cancel task'
  return statusLabel(target)
}
function primaryTarget(task, target) {
  if (!task) return false
  if (task.status === 'backlog' || task.status === 'blocked' || task.status === 'needs_planning') return target === 'ready'
  if (task.status === 'review') return target === 'done'
  return false
}
function statusLabel(status = '') { return status.replaceAll('_', ' ') }
function shortBranch(branch = '') { return branch.split('/').pop() || branch }
function attemptLabel(count = 0) {
  if (!count) return 'No attempts yet'
  return count === 1 ? '1 attempt' : `${count} attempts`
}
function formatTime(value) {
  if (!value) return ''
  return new Date(value).toLocaleString()
}
function formatClock(value) {
  if (!value) return ''
  return new Date(value).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}
const search = ref('')
const searchQuery = computed(() => search.value.trim())
const searchActive = computed(() => !!searchQuery.value)
const detailActive = computed(() => ['claimed', 'in_progress'].includes(detail.value?.task?.status))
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
  if (openCardMenu.value && !event.target.closest?.('.card-actions-wrap')) openCardMenu.value = ''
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
  const step = el.children[1].offsetLeft - el.children[0].offsetLeft
  el.scrollBy({ left: direction * step })
}
const infoPinned = ref(false)
const formOpen = ref(false)
const editing = ref(null)
const detail = ref(null)
const detailTab = ref('overview')
const logs = ref([])
const selectedAttempt = ref('')
const taskStatusOptions = [
  { value: 'backlog', label: 'Backlog — triage later' },
  { value: 'ready', label: 'Ready — available to AI queue' },
]
const taskKindOptions = [
  { value: 'work', label: 'Work — implementation' },
  { value: 'research', label: 'Research — read-only analysis' },
  { value: 'epic', label: 'Epic — container' },
]
const attemptOptions = computed(() => (detail.value?.attempts || []).map(a => ({
  value: a.id,
  label: `Attempt #${a.attempt_no} · ${a.worker} · ${a.status}`,
})))
const layout = ref('kanban')
const openCardMenu = ref('')
const detailMoreOpen = ref(false)
const deleteConfirmOpen = ref(false)
const draggedTask = ref(null)
const dragOverStatus = ref('')
const savingTask = ref(false)
const queueBusy = ref(false)
const commentBusy = ref(false)
const formError = ref('')
const titleInput = ref(null)
let suppressClick = false
let suppressTimer = null
let logTimer = null
let detailRefreshTimer = null
const comment = ref('')
const form = reactive({ title: '', description: '', context: '', complexity: 3, priority: 3, component: '', labels: '', epic: '', acceptance: '', depends_on: '', write_scope: '', status: 'backlog', requirements: '', constraints: '', verification: '', out_of_scope: '', complexity_reason: '', kind: 'work', parent_id: '' })

const allTasks = computed(() => store.board.tasks || [])
const bindingPending = computed(() => store.board.project_binding?.status === 'needs_binding')
function isAttention(task) {
  return ['review', 'blocked', 'needs_planning'].includes(task.status) || (task.status === 'backlog' && !!(task.failure_reason || task.failure_at))
}
const filterCounts = computed(() => {
  const tasks = allTasks.value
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
  { key: 'active', label: 'Active', count: filterCounts.value.active },
  { key: 'attention', label: 'Needs attention', count: filterCounts.value.attention },
  { key: 'done', label: 'Done', count: filterCounts.value.done },
  { key: 'cancelled', label: 'Cancelled', count: filterCounts.value.cancelled },
])
function setFilter(key) {
  store.boardFilter = key === 'active' ? 'active' : key
  openCardMenu.value = ''
}
const runFilter = computed({
  get: () => store.boardRun || '',
  set: value => { store.boardRun = value },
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
  const run = store.boardRun || ''
  const q = searchQuery.value.toLowerCase()
  return allTasks.value.filter(t => {
    const taskRun = t.run_id || t.batch_id || ''
    if (run === 'manual') { if (taskRun) return false }
    else if (run && taskRun !== run) return false
    if (filter === 'active' && ['done', 'cancelled'].includes(t.status)) return false
    if (filter === 'attention' && !isAttention(t)) return false
    if (filter === 'done' && t.status !== 'done') return false
    if (filter === 'cancelled' && t.status !== 'cancelled') return false
    if (q && ![t.id, t.title, t.description, t.component, t.assignee, t.created_by, t.replaced_by_task_id, t.replaces_task_id, ...(t.labels || [])].join(' ').toLowerCase().includes(q)) return false
    return true
  })
})
const visibleColumns = computed(() => filterColumns[effectiveFilter.value] || columns)
const listTasks = computed(() => [...filteredTasks.value].sort((a, b) => (b.updated_at || '').localeCompare(a.updated_at || '') || b.priority - a.priority))
watch([filteredTasks, () => store.board.tasks, visibleColumns, layout], () => nextTick(measureLanes))
function tasksFor(status) {
  if (status === 'in_progress') {
    return filteredTasks.value.filter(t => t.status === 'in_progress' || t.status === 'claimed')
  }
  return filteredTasks.value.filter(t => t.status === status)
}
let detailVersion = 0
watch(() => store.openTaskId, id => {
  stopLogPolling()
  detail.value = null
  detailTab.value = 'overview'
  logs.value = []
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
function openNew(status = 'backlog') {
  if (store.openTaskId) store.openTaskId = ''
  editing.value = null
  formError.value = ''
  Object.assign(form, { title: '', description: '', context: '', complexity: 3, priority: 3, component: '', labels: '', epic: '', acceptance: '', depends_on: '', write_scope: '', status, requirements: '', constraints: '', verification: '', out_of_scope: '', complexity_reason: '', kind: 'work', parent_id: '' })
  formOpen.value = true
  nextTick(() => titleInput.value?.focus())
}
async function openEdit(task) {
  let source = task
  if (!source?.id) return
  if (!Array.isArray(source.acceptance) || !('write_scope' in source)) {
    try {
      const data = await api.taskDetail(store.workspace.id, source.id, { signal: readSignal() })
      source = data.task || source
    } catch (e) {
      toast(e.message, 'error')
      return
    }
  }
  if (store.openTaskId) store.openTaskId = ''
  editing.value = source
  formError.value = ''
  Object.assign(form, {
    title: source.title, description: source.description, context: source.context,
    complexity: source.complexity, priority: source.priority,
    component: source.component || '', labels: (source.labels || []).join(', '), epic: source.epic || '',
    acceptance: (source.acceptance || []).join('\n'), depends_on: (source.depends_on || []).join(', '),
    write_scope: (source.write_scope || []).join(', '), status: source.status,
    requirements: (source.requirements || []).join('\n'), constraints: (source.constraints || []).join('\n'),
    verification: (source.verification || []).join('\n'), out_of_scope: (source.out_of_scope || []).join('\n'),
    complexity_reason: source.complexity_reason || '', kind: source.kind || 'work', parent_id: source.parent_id || '',
  })
  formOpen.value = true
  nextTick(() => titleInput.value?.focus())
}
async function save() {
  if (savingTask.value) return
  if (!form.title.trim()) {
    formError.value = 'Title is required.'
    titleInput.value?.focus()
    return
  }
  formError.value = ''
  const payload = {
    title: form.title, description: form.description, context: form.context,
    complexity: Number(form.complexity), priority: Number(form.priority),
    component: form.component, epic: form.epic, status: form.status,
    labels: form.labels.split(',').map(x => x.trim()).filter(Boolean),
    depends_on: form.depends_on.split(',').map(x => x.trim()).filter(Boolean),
    write_scope: form.write_scope.split(',').map(x => x.trim()).filter(Boolean),
    acceptance: form.acceptance.split('\n').map(x => x.trim()).filter(Boolean),
    requirements: form.requirements.split('\n').map(x => x.trim()).filter(Boolean),
    constraints: form.constraints.split('\n').map(x => x.trim()).filter(Boolean),
    verification: form.verification.split('\n').map(x => x.trim()).filter(Boolean),
    out_of_scope: form.out_of_scope.split('\n').map(x => x.trim()).filter(Boolean),
    complexity_reason: form.complexity_reason, kind: form.kind, parent_id: form.parent_id,
  }
  savingTask.value = true
  try {
    const updated = editing.value
      ? await api.updateTask(store.workspace.id, editing.value.id, payload, editing.value.revision)
      : await api.createTask(store.workspace.id, payload)
    formOpen.value = false
    await refreshBoard()
    if (store.openTaskId && detail.value?.task?.id === store.openTaskId) loadDetail(store.openTaskId, true)
    toast(updated ? (editing.value ? 'Task updated' : 'Task created') : 'Task saved')
  } catch (e) {
    if (e.status === 409) {
      await refreshBoard().catch(() => {})
      if (store.openTaskId) await loadDetail(store.openTaskId, true).catch(() => {})
      toast('Task changed on the server. The board was refreshed; reopen the editor and try again.', 'error')
    } else {
      toast(e.message, 'error')
    }
  }
  finally { savingTask.value = false }
}
async function move(task, status) {
  if (!task || task.status === status) return
  if (status === 'in_progress' && task.status === 'ready') {
    toast('Use Start queue to let a worker claim this task', 'error')
    return
  }
  openCardMenu.value = ''
  try {
    await api.transition(store.workspace.id, task.id, status, task.revision)
    await refreshBoard()
    if (store.openTaskId === task.id) await loadDetail(task.id, true)
    toast(`${task.id} → ${statusLabel(status)}`)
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
function toggleCardMenu(task, event) {
  event?.stopPropagation?.()
  openCardMenu.value = openCardMenu.value === task.id ? '' : task.id
}
function closeCardMenus() { openCardMenu.value = '' }
function dragStart(task, e) {
  draggedTask.value = task
  dragOverStatus.value = ''
  suppressClick = true
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', task.id)
  }
}
function dragEnd() {
  draggedTask.value = null
  dragOverStatus.value = ''
  clearTimeout(suppressTimer)
  suppressTimer = setTimeout(() => { suppressClick = false }, 180)
}
function dragOver(status, e) {
  if (!canDrop(draggedTask.value, status)) {
    dragOverStatus.value = ''
    return
  }
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  dragOverStatus.value = status
}
function drop(status, e) {
  e.preventDefault()
  const task = draggedTask.value
  dragOverStatus.value = ''
  draggedTask.value = null
  if (task && canDrop(task, status)) move(task, status)
  clearTimeout(suppressTimer)
  suppressTimer = setTimeout(() => { suppressClick = false }, 180)
}
const otherRuns = computed(() => (store.board.team_runs || []).filter(r => r.id !== store.conclave?.run?.id))
async function openTeam(id) {
  if (await openSession(id, 'conclave')) store.view = 'chat'
}
async function approvePlan() {
  await conclaveAction('approve')
  await refreshBoard()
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
    toast(`${task.id} deleted`)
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
function openDetail(task) {
  if (suppressClick) return
  openCardMenu.value = ''
  if (store.openTaskId === task.id) return loadDetail(task.id, true)
  store.openTaskId = task.id
}
async function loadDetail(id, keepTab = false) {
  const version = ++detailVersion
  const previousAttempt = selectedAttempt.value
  try {
    const data = await api.taskDetail(store.workspace.id, id, { signal: readSignal() })
    if (version !== detailVersion || store.openTaskId !== id) return
    detail.value = data
    const attempts = data.attempts || []
    if (!keepTab) {
      detailTab.value = 'overview'
      logs.value = []
      selectedAttempt.value = attempts.at(-1)?.id || ''
      stopLogPolling()
    } else if (detailTab.value === 'logs') {
      selectedAttempt.value = attempts.some(a => a.id === previousAttempt) ? previousAttempt : (attempts.at(-1)?.id || '')
      await loadLogs()
      startLogPolling()
    } else {
      selectedAttempt.value = attempts.some(a => a.id === previousAttempt) ? previousAttempt : (attempts.at(-1)?.id || '')
    }
  } catch (e) {
    if (version !== detailVersion || store.openTaskId !== id) return
    toast(e.message, 'error')
    closeDetail()
  }
}
let logFailures = 0
async function loadLogs() {
  if (!detail.value?.task?.id || !selectedAttempt.value) { logs.value = []; return true }
  try {
    logs.value = (await api.taskLogs(store.workspace.id, detail.value.task.id, selectedAttempt.value, { signal: readSignal() })).logs || []
    logFailures = 0
    return true
  } catch (e) {
    logFailures++
    if (!document.hidden) toast(e.message, 'error')
    return false
  }
}
function setDetailTab(tab) {
  detailTab.value = tab
  if (tab === 'logs') { loadLogs(); startLogPolling() } else stopLogPolling()
}
function scheduleLogPolling(delay = 2000) {
  if (logTimer) { clearTimeout(logTimer); logTimer = null }
  if (document.hidden || detailTab.value !== 'logs' || !store.openTaskId || !detailActive.value) return
  logTimer = setTimeout(async () => {
    logTimer = null
    if (document.hidden || detailTab.value !== 'logs' || !store.openTaskId || !detailActive.value) return
    const ok = await loadLogs()
    if (document.hidden || detailTab.value !== 'logs' || !store.openTaskId || !detailActive.value) return
    scheduleLogPolling(ok ? 2000 : Math.min(2000 * 2 ** Math.min(logFailures, 4), 30000))
  }, delay)
}
function startLogPolling() {
  if (document.hidden || !detailActive.value) { stopLogPolling(); return }
  scheduleLogPolling()
}
function stopLogPolling() { if (logTimer) { clearTimeout(logTimer); logTimer = null } }
function onLogVisibility() {
  if (document.hidden) { stopLogPolling(); return }
  if (detailTab.value === 'logs' && store.openTaskId) { loadLogs(); startLogPolling() }
}
function closeDetail() {
  detailMoreOpen.value = false
  deleteConfirmOpen.value = false
  store.openTaskId = ''
}
function onEscape(event) {
  if (event.key !== 'Escape') return
  if (openCardMenu.value) { openCardMenu.value = ''; event.stopPropagation(); return }
  if (detailMoreOpen.value) { detailMoreOpen.value = false; event.stopPropagation(); return }
  if (infoPinned.value) { infoPinned.value = false; event.stopPropagation() }
}
onBeforeUnmount(() => {
  detailVersion++
  stopLogPolling()
  clearTimeout(detailRefreshTimer)
  clearTimeout(suppressTimer)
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
async function queue(action) {
  if (queueBusy.value) return
  queueBusy.value = true
  try {
    await api.queue(store.workspace.id, action)
    await refreshBoard()
    await refreshState(false)
    toast(action === 'start' ? 'Queue started' : 'Queue paused')
  } catch (e) { toast(e.message, 'error') }
  finally { queueBusy.value = false }
}
const detailTask = computed(() => detail.value?.task)
const activeBlockers = computed(() => {
  if (Array.isArray(detail.value?.active_blockers)) return detail.value.active_blockers
  return (detailTask.value?.blockers || []).filter(b => !b.resolved_at)
})
const blockerHistory = computed(() => detail.value?.blocker_history || [])
const isActiveStatus = computed(() => ['claimed', 'in_progress'].includes(detailTask.value?.status))
const originSession = computed(() => detailTask.value?.origin_session_id ? store.sessions.find(s => s.id === detailTask.value.origin_session_id) : null)
const originMode = computed(() => detailTask.value?.created_by === 'master' ? 'conclave' : originSession.value?.mode)
async function openOrigin() {
  const id = detailTask.value?.origin_session_id
  if (!id) return
  if (await openSession(id, originMode.value)) { closeDetail(); store.view = 'chat' }
}
const results = computed(() => detail.value?.results || [])
const pendingResult = computed(() => results.value.find(r => r.verdict === 'pending') || null)
const latestResult = computed(() => results.value[0] || null)
const statusActions = computed(() => {
  const task = detailTask.value
  if (!task) return []
  return taskTransitions(task)
    .map(target => ({ target, label: transitionLabel(task, target), primary: primaryTarget(task, target) }))
    .sort((a, b) => Number(b.primary) - Number(a.primary))
})
function taskFromBoard(id) {
  if (!id) return null
  return allTasks.value.find(t => t.id === id) || { id }
}
function cardBlockers(task) {
  return (task?.blockers || []).filter(b => !b.resolved_at)
}
function replacedByFor(task) {
  if (!task?.id) return []
  return allTasks.value.filter(t => t.replaces_task_id === task.id)
}
const replacesTask = computed(() => detailTask.value?.replaces_task_id ? taskFromBoard(detailTask.value.replaces_task_id) : null)
const replacedByTasks = computed(() => {
  const id = detailTask.value?.id
  if (!id) return []
  return allTasks.value.filter(t => t.replaces_task_id === id)
})
const queueLabel = computed(() => {
  if (store.board.queue?.running) return 'Pause queue'
  if (store.conclave?.run?.phase === 'paused') return 'Resume run'
  return `Start queue (${stats.value.ready} ready)`
})
const queueHint = computed(() => {
  if (store.board.queue?.running) return 'Pause claiming Ready tasks'
  if (stats.value.ready > 0) return `${stats.value.ready} Ready task(s) can be claimed by workers.`
  return 'No Ready tasks. Move a task to Ready to let the queue claim it.'
})

function splitTool(content) {
  const text = content || ''
  const idx = text.indexOf(' ')
  if (idx < 0) return { name: text || 'tool', args: '' }
  return { name: text.slice(0, idx), args: text.slice(idx + 1) }
}
function detectLanguage(name, args, content) {
  if (name === 'shell') return 'bash'
  if ((content || '').includes('diff --git') || (content || '').trimStart().startsWith('@@')) return 'diff'
  const m = (args || '').match(/"path"\s*:\s*"([^"]+)"/)
  if (m) {
    const ext = m[1].split('.').pop().toLowerCase()
    const map = { go: 'go', ts: 'typescript', tsx: 'typescript', js: 'javascript', jsx: 'javascript', rs: 'rust', py: 'python', json: 'json', md: 'markdown', yaml: 'yaml', yml: 'yaml', sh: 'bash', sql: 'sql', css: 'css', html: 'xml' }
    if (map[ext]) return map[ext]
  }
  const t = (content || '').trimStart()
  if (t.startsWith('{') || t.startsWith('[')) return 'json'
  return ''
}
const groupedLogs = computed(() => {
  const out = []
  for (let i = 0; i < logs.value.length; i++) {
    const l = logs.value[i]
    if (l.kind === 'tool_call') {
      const t = splitTool(l.content)
      const next = logs.value[i + 1]
      let result = null
      if (next && (next.kind === 'tool_result' || next.level === 'error')) {
        result = next
        i++
      }
      out.push({ type: 'tool', call: l, name: t.name, args: t.args, result, lang: detectLanguage(t.name, t.args, result?.content) })
    } else {
      out.push({ type: 'single', log: l })
    }
  }
  return out
})
const stats = computed(() => {
  const tasks = allTasks.value
  return {
    total: tasks.length,
    done: tasks.filter(t => t.status === 'done').length,
    ready: tasks.filter(t => t.status === 'ready').length,
    active: tasks.filter(t => t.status === 'in_progress' || t.status === 'claimed').length,
    review: tasks.filter(t => t.status === 'review').length,
    blocked: tasks.filter(t => t.status === 'blocked').length,
    cancelled: tasks.filter(t => t.status === 'cancelled').length,
    searchMatches: filteredTasks.value.length,
  }
})
</script>

<template>
  <section class="board-shell">
    <header class="board-head">
      <div class="board-title-block">
        <div class="board-title-row">
          <h2 id="board-title" tabindex="-1">Project board</h2>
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
          <div class="lane-controls" v-if="canScrollLeft || canScrollRight">
            <button class="icon-btn" aria-label="Previous column" :disabled="!canScrollLeft" @click="shiftLanes(-1)"><ChevronLeft/></button>
            <button class="icon-btn" aria-label="Next column" :disabled="!canScrollRight" @click="shiftLanes(1)"><ChevronRight/></button>
          </div>
        </div>
        <div class="board-stats" role="status" aria-live="polite">
          <template v-if="searchActive">
            <span><b>{{ stats.searchMatches }}</b> of {{ stats.total }} matching</span>
          </template>
          <template v-else>
            <span class="completion-summary"><b>{{ stats.done }}</b> of {{ stats.total }} completed</span>
            <button v-for="chip in filterChips" :key="chip.key" type="button" :class="['filter-chip', chip.key, { selected: effectiveFilter === chip.key }]" :aria-pressed="effectiveFilter === chip.key" @click="setFilter(chip.key)">
              {{ chip.label }} <b>{{ chip.count }}</b>
            </button>
          </template>
          <progress v-if="stats.total" :max="stats.total" :value="stats.done" aria-label="Completed tasks"/>
        </div>
      </div>
      <div v-if="!bindingPending" class="board-actions">
        <div class="board-search">
          <Search/>
          <input v-model="search" class="search" aria-label="Search tasks" placeholder="Search tasks…" @keydown.esc.stop="clearSearch" />
          <button v-if="search" class="search-clear" aria-label="Clear search" @click="clearSearch"><X/></button>
        </div>
        <AppSelect v-model="runFilter" :options="runOptions" aria-label="Filter by run" />
        <div class="view-toggle" role="group" aria-label="Board layout">
          <button type="button" :class="{ active: layout === 'kanban' }" :aria-pressed="layout === 'kanban'" aria-label="Kanban view" title="Kanban" @click="layout = 'kanban'"><Kanban/></button>
          <button type="button" :class="{ active: layout === 'list' }" :aria-pressed="layout === 'list'" aria-label="List view" title="List by status" @click="layout = 'list'"><List/></button>
        </div>
        <button class="btn ghost queue-btn" :class="{ running: store.board.queue?.running }" :disabled="queueBusy" :title="queueHint" :aria-label="queueLabel" @click="queue(store.board.queue?.running ? 'pause' : 'start')">
          <component :is="store.board.queue?.running ? Pause : Play"/>
          {{ queueLabel }}
        </button>
        <button class="btn ghost" @click="openNew('backlog')"><Plus/> Backlog</button>
        <button class="btn primary" @click="openNew('ready')"><Plus/> Ready for AI</button>
      </div>
    </header>

    <div v-for="run in otherRuns" :key="run.id" class="plan-approval-banner">
      <div><b>Team · {{ run.title }}</b><p>{{ run.phase.replaceAll('_', ' ') }}</p></div>
      <button class="btn" :disabled="store.busy" @click="openTeam(run.session_id)">Open team session</button>
    </div>
    <div v-if="store.conclave?.pending_plan && store.conclave?.run?.phase === 'awaiting_approval'" class="plan-approval-banner">
      <div>
        <b>Team plan awaiting approval · {{ store.conclave.pending_plan.goal }}</b>
        <p>{{ store.conclave.pending_plan.tasks?.length || 0 }} tasks are in Backlog as a draft. Approve the plan to move them to Ready and start workers.</p>
      </div>
      <button class="btn primary" :disabled="store.busy || store.conclave?.busy" @click="approvePlan">{{ (store.busy || store.conclave?.busy) ? 'Coordinator is finishing…' : 'Approve & start' }}</button>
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

    <div v-else-if="!stats.total" class="board-empty">
      <div class="empty-mark"><Kanban/></div>
      <h3>No tasks yet</h3>
      <p>Capture work in Backlog for later, or add a Ready task for the AI queue.</p>
      <div class="board-empty-actions">
        <button class="btn" @click="openNew('backlog')"><Plus/> Add to Backlog</button>
        <button class="btn primary" @click="openNew('ready')"><Plus/> Add Ready for AI</button>
      </div>
    </div>

    <div v-else-if="searchActive && !stats.searchMatches" class="board-empty">
      <div class="empty-mark"><SearchX/></div>
      <h3>No tasks match “{{ searchQuery }}”</h3>
      <p>Try another title, ID, component, worker or label.</p>
      <button class="btn" @click="clearSearch"><X/> Clear search</button>
    </div>

    <template v-else>
      <div v-if="layout === 'kanban'" ref="lanes" class="board-columns" :style="{ '--column-count': visibleColumns.length }" :class="{ dragging: !!draggedTask }" @scroll="measureLanes" @pointerdown="suppressClick = false">
        <div v-for="[key, label, hint] in visibleColumns" :key="key" :class="['board-column', key, { 'drag-over': dragOverStatus === key, 'drop-target': draggedTask && canDrop(draggedTask, key), 'drop-blocked': draggedTask && !canDrop(draggedTask, key) }]" @dragover="dragOver(key, $event)" @dragleave.self="dragOverStatus = ''" @drop="drop(key, $event)">
          <div class="column-head" :title="hint">
            <span>{{ label }}</span>
            <span v-if="draggedTask && canDrop(draggedTask, key)" class="drop-hint">Drop</span>
            <span class="count">{{ tasksFor(key).length }}</span>
          </div>
          <div class="column-body">
            <article v-for="task in tasksFor(key)" :key="task.id" :data-task-id="task.id" tabindex="0" role="button" :aria-label="task.id + ': ' + task.title" @keydown.enter.self="openDetail(task)" @keydown.space.self.prevent="openDetail(task)" :class="['task-card', 'p' + task.priority, { dragging: draggedTask?.id === task.id }]" draggable="true" @dragstart="dragStart(task, $event)" @dragend="dragEnd" @click="openDetail(task)">
              <div class="task-top">
                <span class="task-id">{{ task.id }}</span>
                <span class="chip p" :title="'Priority ' + task.priority">P{{ task.priority }}</span>
                <span class="chip c" :title="'Complexity ' + task.complexity">C{{ task.complexity }}</span>
                <span v-if="task.kind === 'research'" class="chip research">research</span>
                <span v-if="task.status === 'claimed'" class="chip claimed">claimed</span>
                <span v-if="task.failure_at || task.failure_reason" class="task-failed-badge">FAILED</span>
                <div class="card-actions-wrap" @click.stop>
                  <button type="button" class="card-actions-btn" :aria-label="`Actions for ${task.id}`" aria-haspopup="menu" :aria-expanded="openCardMenu === task.id" @click="toggleCardMenu(task, $event)"><MoreHorizontal/></button>
                  <div v-if="openCardMenu === task.id" class="card-actions-menu" role="menu" :aria-label="`Move ${task.id}`" @click.stop>
                    <button v-for="target in taskTransitions(task)" :key="target" type="button" role="menuitem" @click="move(task, target)">{{ transitionLabel(task, target) }}</button>
                    <button v-if="!taskTransitions(task).length" type="button" role="menuitem" disabled>No transitions</button>
                  </div>
                </div>
              </div>
              <h3>{{ task.title }}</h3>
              <div v-if="cardBlockers(task).length" class="task-blockers">
                <button v-for="b in cardBlockers(task)" :key="b.kind + b.ref_id" :title="b.reason" @click.stop="openBlocker(b)">
                  Blocked by {{ b.kind === 'question' ? 'question ' + b.ref_id : b.ref_id }}
                </button>
              </div>
              <div v-if="task.cancel_reason || task.replaces_task_id || replacedByFor(task).length" class="task-links-note">
                <span v-if="task.replaces_task_id">Replaces <button class="link-btn" @click.stop="openRelatedTask(task.replaces_task_id)">{{ task.replaces_task_id }}</button></span>
                <span v-for="next in replacedByFor(task)" :key="next.id">Replaced by <button class="link-btn" @click.stop="openRelatedTask(next.id)">{{ next.id }}</button></span>
                <span v-if="task.status === 'cancelled' && task.cancel_reason" class="cancel-note">Cancelled: {{ task.cancel_reason }}</span>
              </div>
              <div v-if="task.component || task.labels?.length" class="task-meta">
                <span v-if="task.component" class="tag">{{ task.component }}</span>
                <span v-for="l in task.labels" :key="l" class="tag">{{ l }}</span>
              </div>
              <div class="task-bottom">
                <span class="task-owner" :title="task.assignee ? 'Assigned to ' + task.assignee : 'Created by ' + task.created_by"><UserRound/><span>{{ task.assignee || task.created_by }}</span></span>
                <span v-if="task.attempts" class="attempt-chip">{{ attemptLabel(task.attempts) }}</span>
                <span v-if="task.branch" class="branch" :title="task.branch"><GitBranch/><span>{{ shortBranch(task.branch) }}</span></span>
              </div>
            </article>
            <button v-if="!searchActive && effectiveFilter === 'active' && ['backlog','ready'].includes(key)" class="column-empty" @click="openNew(key)">
              <span>＋</span><span>Add task</span>
            </button>
            <div v-else-if="!tasksFor(key).length" class="column-placeholder">{{ searchActive ? 'No matches' : 'No tasks' }}</div>
          </div>
        </div>
      </div>
      <div v-else class="board-list" role="list" aria-label="Tasks as list">
        <button v-for="task in listTasks" :key="task.id" type="button" class="board-list-row" role="listitem" @click="openDetail(task)">
          <span class="task-id">{{ task.id }}</span>
          <span class="list-title">{{ task.title }}</span>
          <span :class="['status-pill', task.status]">{{ statusLabel(task.status) }}</span>
          <span class="list-meta">{{ attemptLabel(task.attempts) }}<template v-if="task.branch"> · {{ shortBranch(task.branch) }}</template></span>
        </button>
        <div v-if="!listTasks.length" class="column-placeholder">No tasks in this filter</div>
      </div>
    </template>


    <AppDialog :open="formOpen" panel-class="wide task-modal" title-id="task-form-title" initial-focus="input[placeholder='Short, actionable task title']" fallback-focus="#board-title" @close="formOpen = false">
        <header class="modal-head">
          <div>
            <span class="modal-eyebrow">Board task</span>
            <h3 id="task-form-title">{{ editing ? 'Edit ' + editing.id : 'New task' }}</h3>
            <p>{{ editing ? 'Update task details and scope.' : 'Create a work item for the board or the AI queue.' }}</p>
          </div>
          <button class="modal-close" aria-label="Close task form" @click="formOpen = false">×</button>
        </header>

        <div class="task-form">
          <div class="form-column">
          <section class="form-section">
            <h4>Basics</h4>
            <label class="field full">
              <span>Title <em>*</em></span>
              <input ref="titleInput" v-model="form.title" :class="{ invalid: formError }" :aria-invalid="!!formError" autofocus placeholder="Short, actionable task title" @input="formError = ''" />
              <small v-if="formError" class="field-error">{{ formError }}</small>
            </label>
            <label class="field full">
              <span>Description</span>
              <textarea v-model="form.description" rows="3" placeholder="What needs to be done?"></textarea>
            </label>
            <label class="field full">
              <span>Background / context</span>
              <textarea v-model="form.context" rows="3" placeholder="Why this task exists, links, relevant files and decisions…"></textarea>
            </label>
            <label class="field full">
              <span>Requirements</span>
              <textarea v-model="form.requirements" rows="3" placeholder="One requirement per line"></textarea>
            </label>
            <label class="field full">
              <span>Constraints</span>
              <textarea v-model="form.constraints" rows="2" placeholder="One constraint per line"></textarea>
            </label>
            <label class="field full">
              <span>Verification</span>
              <textarea v-model="form.verification" rows="2" placeholder="Commands or checks, one per line"></textarea>
            </label>
          </section>
          </div>

          <div class="form-column">
          <section class="form-section">
            <h4>Execution</h4>
            <div class="form-row">
              <div class="field">
                <span>Complexity <em>*</em></span>
                <div class="choice-row">
                  <button v-for="n in 5" :key="n" type="button" :class="{ active: form.complexity === n }" @click="form.complexity = n">{{ n }}</button>
                </div>
                <small>1 — trivial · 5 — expert. Determines which worker tier can take it.</small>
              </div>
              <div class="field">
                <span>Priority <em>*</em></span>
                <div class="choice-row priority-row">
                  <button v-for="n in 5" :key="n" type="button" :class="{ active: form.priority === n }" @click="form.priority = n">{{ n }}</button>
                </div>
                <small>5 runs first. Lower priority tasks age in the queue.</small>
              </div>
            </div>
            <div class="form-row">
              <label class="field">
                <span>Component</span>
                <input v-model="form.component" placeholder="backend, frontend, infra…" />
              </label>
              <label class="field">
                <span>Epic</span>
                <input v-model="form.epic" placeholder="Parent epic or initiative" />
              </label>
            </div>
            <div class="form-row">
              <div v-if="!editing" class="field">
                <span>Status</span>
                <AppSelect v-model="form.status" :options="taskStatusOptions" aria-label="Task status" />
              </div>
              <div v-else class="field">
                <span>Status</span>
                <span :class="['status-pill', form.status]">{{ statusLabel(form.status) }}</span>
              </div>
              <div class="field">
                <span>Kind</span>
                <AppSelect v-model="form.kind" :options="taskKindOptions" aria-label="Task kind" />
              </div>
            </div>
            <div class="form-row">
              <label class="field">
                <span>Depends on</span>
                <input v-model="form.depends_on" placeholder="CNC-1, CNC-2" />
              </label>
              <label class="field">
                <span>Parent task</span>
                <input v-model="form.parent_id" placeholder="CNC-1" />
              </label>
            </div>
          </section>

          <section class="form-section">
            <h4>Scope & acceptance</h4>
            <label class="field full">
              <span>Labels</span>
              <input v-model="form.labels" placeholder="go, backend, websocket" />
            </label>
            <label class="field full">
              <span>Write scope</span>
              <input v-model="form.write_scope" placeholder="internal/api, web/src, docs" />
              <small>Directories or files the worker is expected to change.</small>
            </label>
            <label class="field full">
              <span>Acceptance criteria</span>
              <textarea v-model="form.acceptance" rows="3" placeholder="One criterion per line&#10;e.g. go test ./... passes&#10;e.g. reconnect works after sleep"></textarea>
            </label>
            <label class="field full">
              <span>Out of scope</span>
              <textarea v-model="form.out_of_scope" rows="2" placeholder="What this task must not touch"></textarea>
            </label>
            <label v-if="form.complexity >= 4" class="field full">
              <span>Complexity reason</span>
              <textarea v-model="form.complexity_reason" rows="2" placeholder="Why is this C4/C5? What makes it risky or cross-cutting?"></textarea>
            </label>
          </section>
          </div>
        </div>

        <footer class="modal-footer">
          <span class="form-tip">
            {{ editing ? 'Status changes use the task actions or drag-and-drop on the board.' : (form.status === 'ready' ? 'Task will be available to the AI queue immediately.' : 'Task will wait in Backlog until moved to Ready.') }}
          </span>
          <div>
            <button class="btn ghost" :disabled="savingTask" @click="formOpen = false">Cancel</button>
            <button class="btn primary" :disabled="savingTask" @click="save">{{ savingTask ? 'Saving…' : (editing ? 'Save changes' : 'Create task') }}</button>
          </div>
        </footer>
    </AppDialog>

    <AppDialog :open="!!detailTask" panel-class="task-detail-modal" backdrop-class="task-detail-backdrop" title-id="task-detail-title" fallback-focus="#board-title" @close="closeDetail">
        <header class="task-detail-head">
          <div class="task-title-wrap">
            <div class="task-title-top">
              <span class="task-id">{{ detailTask.id }}</span>
              <span class="chip p" :title="'Priority ' + detailTask.priority">P{{ detailTask.priority }}</span>
              <span class="chip c" :title="'Complexity ' + detailTask.complexity">C{{ detailTask.complexity }}</span>
              <span :class="['status-pill', detailTask.status]">{{ statusLabel(detailTask.status) }}</span>
              <span v-if="detailTask.kind === 'research'" class="chip research">research</span>
            </div>
            <h2 id="task-detail-title">{{ detailTask.title }}</h2>
            <p v-if="detailTask.component || detailTask.epic">
              <span v-if="detailTask.component">{{ detailTask.component }}</span>
              <span v-if="detailTask.epic"> · {{ detailTask.epic }}</span>
            </p>
          </div>
          <div class="task-detail-tools">
            <div class="task-more">
              <button type="button" class="icon-btn more-btn" aria-label="More task actions" aria-haspopup="menu" :aria-expanded="detailMoreOpen" @click="detailMoreOpen = !detailMoreOpen"><MoreHorizontal/></button>
              <div v-if="detailMoreOpen" class="task-more-menu" role="menu" aria-label="Task actions">
                <button type="button" role="menuitem" :disabled="isActiveStatus" :title="isActiveStatus ? 'Pause or stop running work before deleting' : ''" @click="askDelete">Delete task</button>
              </div>
            </div>
            <button class="modal-close" aria-label="Close task details" @click="closeDetail">×</button>
          </div>
        </header>

        <div class="task-detail-tabs" role="tablist" aria-label="Task details">
          <button role="tab" :aria-selected="detailTab === 'overview'" :class="{ active: detailTab === 'overview' }" @click="setDetailTab('overview')">Overview</button>
          <button role="tab" :aria-selected="detailTab === 'result'" :class="{ active: detailTab === 'result' }" @click="setDetailTab('result')">Result <span v-if="results.length">{{ results.length }}</span></button>
          <button role="tab" :aria-selected="detailTab === 'logs'" :class="{ active: detailTab === 'logs' }" @click="setDetailTab('logs')">Execution logs <span v-if="detail.attempts?.length">{{ detail.attempts.length }}</span></button>
          <button role="tab" :aria-selected="detailTab === 'comments'" :class="{ active: detailTab === 'comments' }" @click="setDetailTab('comments')">Comments & activity <span v-if="detail.comments?.length">{{ detail.comments.length }}</span></button>
        </div>

        <div class="task-detail-body">
          <aside class="task-side">
            <div class="side-block">
              <span class="side-label">Status</span>
              <span :class="['status-pill', detailTask.status]">{{ statusLabel(detailTask.status) }}</span>
            </div>
            <div class="side-block">
              <span class="side-label">Priority / Complexity</span>
              <div class="side-chips"><span class="chip p" :title="'Priority ' + detailTask.priority">P{{ detailTask.priority }}</span><span class="chip c" :title="'Complexity ' + detailTask.complexity">C{{ detailTask.complexity }}</span></div>
            </div>
            <div class="side-block">
              <span class="side-label">Worker</span>
              <b>{{ detailTask.assignee || 'Unassigned' }}</b>
              <small>Created by {{ detailTask.created_by }} · {{ attemptLabel(detailTask.attempts) }}</small>
            </div>
            <div v-if="activeBlockers.length" class="side-block">
              <span class="side-label">Blocked by</span>
              <div class="blocker-list">
                <button v-for="b in activeBlockers" :key="b.kind + b.ref_id" :title="b.reason" @click="openBlocker(b)">
                  {{ b.kind === 'question' ? 'Question: ' + b.ref_id : b.ref_id }}
                </button>
              </div>
            </div>
            <div v-if="originSession" class="side-block">
              <span class="side-label">Origin</span>
              <button class="origin-link" @click="openOrigin"><MessageSquare/>{{ modeLabel(originMode) }} · {{ titleOf(originSession) }}</button>
            </div>
            <div v-if="detailTask.run_id || detailTask.batch_id" class="side-block">
              <span class="side-label">Run</span>
              <code :title="detailTask.run_id || detailTask.batch_id">{{ detailTask.run_id || detailTask.batch_id }}</code>
            </div>
            <div v-if="replacesTask" class="side-block">
              <span class="side-label">Replaces</span>
              <button class="task-link" @click="openRelatedTask(replacesTask.id)">{{ replacesTask.id }}<template v-if="replacesTask.title"> · {{ replacesTask.title }}</template></button>
            </div>
            <div v-if="replacedByTasks.length" class="side-block">
              <span class="side-label">Replaced by</span>
              <div class="task-links">
                <button v-for="next in replacedByTasks" :key="next.id" class="task-link" @click="openRelatedTask(next.id)">{{ next.id }} · {{ statusLabel(next.status) }}</button>
              </div>
            </div>
            <div v-if="detailTask.cancel_reason" class="side-block">
              <span class="side-label">Cancel reason</span>
              <p class="side-note">{{ detailTask.cancel_reason }}</p>
            </div>
            <div v-if="detailTask.branch || detailTask.commit" class="side-block">
              <span class="side-label">Execution</span>
              <code v-if="detailTask.branch" :title="detailTask.branch">{{ detailTask.branch }}</code>
              <code v-if="detailTask.commit" :title="detailTask.commit">{{ detailTask.commit.slice(0,12) }}</code>
            </div>
            <div class="side-block" v-if="detailTask.labels?.length">
              <span class="side-label">Labels</span>
              <div class="task-meta"><span v-for="l in detailTask.labels" :key="l" class="tag">{{ l }}</span></div>
            </div>
            <div class="side-actions">
              <button class="btn ghost" @click="openEdit(detailTask)">Edit task</button>
              <button v-for="action in statusActions" :key="action.target" :class="['btn', action.primary ? 'primary' : 'ghost']" @click="move(detailTask, action.target)">{{ action.label }}</button>
            </div>
          </aside>

          <main class="task-main">
            <div v-if="detailTab === 'overview'" class="overview-pane">
              <div class="detail-outcome" aria-label="Task result summary">
                <div class="outcome-cell"><span>Outcome</span><b :class="['result-verdict', latestResult?.verdict || detailTask.status]">{{ latestResult ? latestResult.verdict : statusLabel(detailTask.status) }}</b></div>
                <div class="outcome-cell"><span>Attempts</span><b>{{ attemptLabel(detailTask.attempts) }}</b></div>
                <div class="outcome-cell"><span>Verification</span><b :class="['verify-state', detailTask.verify_status || 'none']">{{ detailTask.verify_status || 'not recorded' }}</b></div>
                <div class="outcome-cell"><span>Result</span><button v-if="detailTask.commit || results.length" type="button" class="link-btn" @click="setDetailTab('result')">{{ detailTask.commit ? detailTask.commit.slice(0, 8) + ' · View result' : 'View result' }}</button><b v-else>Not recorded</b></div>
                <p v-if="latestResult?.content" class="outcome-text">{{ latestResult.content.slice(0, 420) }}</p>
                <pre v-if="detailTask.verify_output" class="verify-preview">{{ detailTask.verify_output.slice(0, 400) }}</pre>
              </div>
              <div v-if="detailTask.failure_reason" class="task-alert">
                <TriangleAlert/>
                <div><b>Last attempt failed</b><p>{{ detailTask.failure_reason }}</p></div>
              </div>
              <section>
                <h4>Description</h4>
                <p class="task-description">{{ detailTask.description || 'No description.' }}</p>
              </section>
              <section v-if="detailTask.context">
                <h4>Background / context</h4>
                <p class="pre">{{ detailTask.context }}</p>
              </section>
              <section v-if="detailTask.requirements?.length">
                <h4>Requirements</h4><ul class="acceptance-list"><li v-for="a in detailTask.requirements" :key="a">{{ a }}</li></ul>
              </section>
              <section v-if="detailTask.constraints?.length">
                <h4>Constraints</h4><ul class="acceptance-list"><li v-for="a in detailTask.constraints" :key="a">{{ a }}</li></ul>
              </section>
              <section v-if="detailTask.acceptance?.length">
                <h4>Acceptance criteria</h4>
                <ul class="acceptance-list"><li v-for="a in detailTask.acceptance" :key="a">{{ a }}</li></ul>
              </section>
              <section v-if="detailTask.verification?.length">
                <h4>Verification</h4><ul class="acceptance-list"><li v-for="a in detailTask.verification" :key="a"><code>{{ a }}</code></li></ul>
              </section>
              <section v-if="detailTask.out_of_scope?.length">
                <h4>Out of scope</h4><ul class="acceptance-list"><li v-for="a in detailTask.out_of_scope" :key="a">{{ a }}</li></ul>
              </section>
              <section v-if="detailTask.complexity_reason">
                <h4>Complexity reason · C{{ detailTask.complexity }}</h4><p class="pre">{{ detailTask.complexity_reason }}</p>
              </section>
              <section v-if="detailTask.parent_id || detailTask.depends_on?.length || detailTask.write_scope?.length">
                <h4>Scope & dependencies</h4>
                <div v-if="detailTask.parent_id" class="kv">
                  <span>Parent</span>
                  <div class="task-links"><button class="task-link" @click="openRelatedTask(detailTask.parent_id)">{{ detailTask.parent_id }}</button></div>
                </div>
                <div v-if="detailTask.depends_on?.length" class="kv">
                  <span>Depends on</span>
                  <div class="task-links"><button v-for="dep in detailTask.depends_on" :key="dep" class="task-link" @click="openRelatedTask(dep)">{{ dep }}</button></div>
                </div>
                <div v-if="detailTask.write_scope?.length" class="kv"><span>Write scope</span><b>{{ detailTask.write_scope.join(', ') }}</b></div>
              </section>
              <details v-if="blockerHistory.length" class="blocker-history">
                <summary>Earlier blockers ({{ blockerHistory.length }})</summary>
                <ul>
                  <li v-for="b in blockerHistory" :key="b.kind + b.ref_id">
                    <b>{{ b.kind === 'question' ? 'Question' : b.ref_id }}</b> · {{ b.reason }}
                    <small v-if="b.resolved_at">Resolved {{ formatTime(b.resolved_at) }}</small>
                  </li>
                </ul>
              </details>
            </div>

            <div v-else-if="detailTab === 'result'" class="result-pane">
              <div v-if="pendingResult && detailTask.status === 'review'" class="result-actions">
                <div><b>Review result</b><p>Approve the latest result or reject it and return the task to Ready.</p></div>
                <div><button class="btn primary" @click="move(detailTask, 'done')">Approve</button><button class="btn ghost danger" @click="move(detailTask, 'ready')">Reject</button></div>
              </div>
              <div v-if="!results.length" class="empty-log">No result recorded yet.</div>
              <div v-else class="result-list">
                <article v-for="(r, idx) in results" :key="r.id" class="result-version">
                  <header>
                    <b>Result v{{ results.length - idx }}</b>
                    <span>Attempt #{{ r.attempt_no }}</span>
                    <span :class="['result-verdict', r.verdict]">{{ r.verdict }}</span>
                    <time>{{ formatTime(r.created_at) }}</time>
                  </header>
                  <pre>{{ r.content }}</pre>
                  <div v-if="r.feedback" :class="['result-feedback', r.verdict]">
                    <b>Review feedback</b>
                    <p>{{ r.feedback }}</p>
                  </div>
                  <small v-if="r.decided_at">Decided {{ formatTime(r.decided_at) }}<template v-if="r.decided_by"> by {{ r.decided_by }}</template></small>
                </article>
              </div>
            </div>

            <div v-else-if="detailTab === 'logs'" class="logs-pane">
              <div class="log-toolbar">
                <AppSelect v-model="selectedAttempt" :options="attemptOptions" aria-label="Execution attempt" @change="loadLogs" />
                <span class="log-count">{{ logs.length }} entries</span>
                <span class="log-live"><i></i>Live</span>
              </div>
              <div v-if="!detail.attempts?.length" class="empty-log">No attempts yet. Start the queue to see execution logs.</div>
              <div v-else-if="!logs.length" class="empty-log">No log entries yet.</div>
              <div v-else class="log-list">
                <template v-for="(g, gi) in groupedLogs" :key="gi">
                  <div v-if="g.type === 'tool'" :class="['log-tool-group', { failed: g.result?.level === 'error' }]">
                    <div class="log-tool-head">
                      <span class="log-dot"></span>
                      <b>{{ g.name }}</b>
                      <code v-if="g.args" :title="g.args">{{ g.args }}</code>
                      <span class="log-tool-status">{{ g.result ? (g.result.level === 'error' ? 'failed' : 'done') : 'running' }}</span>
                      <span class="log-tool-time">{{ formatClock(g.call.created_at) }}</span>
                    </div>
                    <div v-if="g.result" class="log-tool-result">
                      <pre><code class="hljs" v-html="highlight(g.result.content, g.lang)"></code></pre>
                    </div>
                  </div>
                  <div v-else :class="['log-entry', g.log.level, g.log.kind]">
                    <div class="log-head"><span>{{ formatClock(g.log.created_at) }}</span><b>{{ g.log.kind.replace('_',' ') }}</b></div>
                    <pre><code class="hljs" v-html="highlight(g.log.content, detectLanguage('', '', g.log.content))"></code></pre>
                  </div>
                </template>
              </div>
            </div>

            <div v-else class="comments-pane">
              <section>
                <h4>Comments</h4>
                <div class="comments">
                  <div v-for="c in detail.comments || []" :key="c.id" class="comment">
                    <div class="comment-head"><b>{{ c.author }}</b><time>{{ formatTime(c.created_at) }}</time></div>
                    <p>{{ c.body }}</p>
                  </div>
                  <div v-if="!detail.comments?.length" class="muted">No comments yet.</div>
                </div>
                <div class="comment-box">
                  <textarea v-model="comment" rows="2" placeholder="Write a comment…"></textarea>
                  <button class="btn" :disabled="commentBusy || !comment.trim()" @click="sendComment">{{ commentBusy ? 'Sending…' : 'Comment' }}</button>
                </div>
              </section>
              <section>
                <h4>Activity</h4>
                <div class="activity">
                  <div v-for="e in detail.events || []" :key="e.id" class="activity-row">
                    <time>{{ formatClock(e.created_at) }}</time>
                    <span>{{ e.actor }}</span> {{ e.type }} <em v-if="e.data">{{ e.data }}</em>
                  </div>
                  <div v-if="!detail.events?.length" class="muted">No activity yet.</div>
                </div>
              </section>
            </div>
          </main>
        </div>
    </AppDialog>

    <AppDialog :open="deleteConfirmOpen" panel-class="confirm-dialog" title-id="delete-task-title" fallback-focus="#board-title" @close="deleteConfirmOpen = false">
      <header class="modal-head">
        <div>
          <span class="modal-eyebrow">Delete task</span>
          <h3 id="delete-task-title">Delete {{ detailTask?.id }}?</h3>
          <p>This removes the task, its attempts and its logs. The change cannot be undone.</p>
        </div>
      </header>
      <footer class="modal-footer">
        <span class="form-tip">Task files and commits remain in Git.</span>
        <div>
          <button type="button" class="btn ghost" @click="deleteConfirmOpen = false">Cancel</button>
          <button type="button" class="btn danger" @click="confirmDelete">Delete task</button>
        </div>
      </footer>
    </AppDialog>
  </section>
</template>
