<script setup>
import { computed, defineAsyncComponent, ref } from 'vue'
import { Check, Link2, MessageSquare, MoreHorizontal, TriangleAlert } from '@lucide/vue'
import { vHighlight } from '../highlight'
import { openSession, store, toast } from '../store'
import { modeLabel, titleOf } from '../conversations'
import { attemptLabel, formatClock, formatTime, primaryTarget, statusLabel, taskTransitions, transitionLabel } from '../boardFormat'
import { detectLanguage, groupLogs } from '../boardLogs'
import AppSelect from './AppSelect.vue'
import AppDialog from './AppDialog.vue'

const MarkdownMessage = defineAsyncComponent(() => import('./MarkdownMessage.vue'))
const props = defineProps({
  detail: { type: Object, default: null },
  detailTab: { type: String, default: 'overview' },
  selectedAttempt: { type: String, default: '' },
  logs: { type: Array, default: () => [] },
  liveLogs: Boolean,
  comment: { type: String, default: '' },
  commentBusy: Boolean,
  detailMoreOpen: Boolean,
})
const emit = defineEmits(['close', 'tab', 'update:selectedAttempt', 'update:comment', 'update:detailMoreOpen', 'comment', 'move', 'edit', 'blocker', 'related', 'delete'])

const detailTask = computed(() => props.detail?.task)
const moreButton = ref(null)
const detailBody = ref(null)
const copied = ref('')
async function copyLink(id) {
  try {
    await navigator.clipboard.writeText(window.location.href)
    copied.value = id
    setTimeout(() => { if (copied.value === id) copied.value = '' }, 2000)
  } catch { toast('Clipboard unavailable. Copy the address from the browser.', 'error') }
}
function dismissMenu(event) {
  if (!props.detailMoreOpen) return
  event.preventDefault()
  event.stopPropagation()
  emit('update:detailMoreOpen', false)
  moreButton.value?.focus()
}
const selectedAttemptValue = computed({ get: () => props.selectedAttempt, set: value => emit('update:selectedAttempt', value) })
const commentValue = computed({ get: () => props.comment, set: value => emit('update:comment', value) })
const attemptOptions = computed(() => (props.detail?.attempts || []).map(a => ({
  value: a.id,
  label: `Attempt #${a.attempt_no} · ${a.worker} · ${a.status}`,
})))
const allTasks = computed(() => store.board.tasks || [])
const activeBlockers = computed(() => {
  if (Array.isArray(props.detail?.active_blockers)) return props.detail.active_blockers
  return (detailTask.value?.blockers || []).filter(b => !b.resolved_at)
})
const blockerHistory = computed(() => props.detail?.blocker_history || [])
const isActiveStatus = computed(() => ['claimed', 'in_progress'].includes(detailTask.value?.status))
const originSession = computed(() => detailTask.value?.origin_session_id ? store.sessions.find(s => s.id === detailTask.value.origin_session_id) : null)
const originMode = computed(() => detailTask.value?.created_by === 'master' ? 'conclave' : originSession.value?.mode)
const results = computed(() => props.detail?.results || [])
const sourceResults = ref(new Set())
const pendingResult = computed(() => results.value.find(r => r.verdict === 'pending') || null)
const latestResult = computed(() => results.value[0] || null)
const statusActions = computed(() => {
  const task = detailTask.value
  if (!task) return []
  return taskTransitions(task)
    .filter(target => !(task.status === 'review' && pendingResult.value && ['done', 'ready'].includes(target)))
    .map(target => ({ target, label: transitionLabel(task, target), primary: primaryTarget(task, target) }))
    .sort((a, b) => Number(b.primary) - Number(a.primary))
})
function taskFromBoard(id) {
  if (!id) return null
  return allTasks.value.find(t => t.id === id) || { id }
}
const replacesTask = computed(() => detailTask.value?.replaces_task_id ? taskFromBoard(detailTask.value.replaces_task_id) : null)
const replacedByTasks = computed(() => {
  const id = detailTask.value?.id
  if (!id) return []
  return allTasks.value.filter(t => t.replaces_task_id === id)
})
const groupedLogs = computed(() => groupLogs(props.logs))

function setTab(tab) {
  detailBody.value?.scrollTo(0, 0)
  detailBody.value?.querySelector('.task-main')?.scrollTo(0, 0)
  emit('tab', tab)
}
function move(task, target) {
  emit('update:detailMoreOpen', false)
  emit('move', task, target)
}
function openBlocker(blocker) { emit('blocker', blocker) }
function openRelatedTask(taskId) { if (taskId) emit('related', taskId) }
async function openOrigin() {
  const id = detailTask.value?.origin_session_id
  if (!id) return
  if (await openSession(id, originMode.value)) {
    emit('close')
    store.view = 'chat'
  }
}
</script>

<template>
    <AppDialog :open="!!detailTask" panel-class="task-detail-modal" backdrop-class="task-detail-backdrop" title-id="task-detail-title" fallback-focus="#board-title" @close="emit('close')">
        <header class="task-detail-head">
          <div class="task-title-wrap">
            <div class="task-title-top">
              <button class="task-id copy-task-link" title="Copy task link" aria-label="Copy task link" @click="copyLink(detailTask.id)">
                {{ detailTask.id }}<Check v-if="copied === detailTask.id"/><Link2 v-else/>
              </button>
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
            <div class="task-more" @keydown.esc="dismissMenu" @focusout="!$event.currentTarget.contains($event.relatedTarget) && emit('update:detailMoreOpen', false)">
              <button ref="moreButton" type="button" class="icon-btn more-btn" aria-label="More task actions" aria-haspopup="menu" :aria-expanded="detailMoreOpen" @click="emit('update:detailMoreOpen', !detailMoreOpen)"><MoreHorizontal/></button>
              <div v-if="detailMoreOpen" class="task-more-menu" role="menu" aria-label="Task actions">
                <button v-for="action in statusActions.filter(a => !a.primary)" :key="action.target" role="menuitem" @click="move(detailTask, action.target)">{{ action.label }}</button>
                <button type="button" role="menuitem" class="delete-task" :disabled="isActiveStatus" :title="isActiveStatus ? 'Pause or stop running work before deleting' : ''" @click="emit('delete')">Delete task</button>
              </div>
            </div>
            <button class="modal-close" aria-label="Close task details" @click="emit('close')">×</button>
          </div>
        </header>

        <div class="task-detail-tabs" role="tablist" aria-label="Task details">
          <button role="tab" :aria-selected="detailTab === 'overview'" :class="{ active: detailTab === 'overview' }" @click="setTab('overview')">Overview</button>
          <button role="tab" :aria-selected="detailTab === 'result'" :class="{ active: detailTab === 'result' }" @click="setTab('result')">Result <span v-if="results.length">{{ results.length }}</span></button>
          <button role="tab" aria-label="Execution logs" :aria-selected="detailTab === 'logs'" :class="{ active: detailTab === 'logs' }" @click="setTab('logs')"><span class="tab-long">Execution logs</span><span class="tab-short">Logs</span> <span v-if="detail.attempts?.length">{{ detail.attempts.length }}</span></button>
          <button role="tab" aria-label="Comments & activity" :aria-selected="detailTab === 'comments'" :class="{ active: detailTab === 'comments' }" @click="setTab('comments')">Comments<span class="tab-long"> &amp; activity</span> <span v-if="detail.comments?.length">{{ detail.comments.length }}</span></button>
        </div>

        <div :key="detailTask.id" class="task-detail-body" ref="detailBody">
          <aside class="task-side">
            <div class="side-block">
              <span class="side-label">Worker</span>
              <b>{{ detailTask.assignee || detailTask.worker_id || 'Unassigned' }}</b>
              <small>Created by {{ detailTask.created_by }}</small>
              <small>Updated {{ formatTime(detailTask.updated_at) }}</small>
              <button v-if="detailTask.attempts" class="link-btn" @click="setTab('logs')">{{ attemptLabel(detailTask.attempts) }} · View logs</button>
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
              <button v-if="detailTask.status === 'review' && pendingResult && detailTab !== 'result'" class="btn primary" @click="setTab('result')">Review result</button>
              <template v-if="detailTask.status !== 'review' || !pendingResult">
                <button v-for="action in statusActions.filter(a => a.primary)" :key="action.target" class="btn primary" @click="move(detailTask, action.target)">{{ action.label }}</button>
              </template>
              <button class="btn ghost" @click="emit('edit', detailTask)">Edit task</button>
            </div>
          </aside>

          <main class="task-main">
            <div v-if="detailTab === 'overview'" class="overview-pane">
              <section v-if="activeBlockers.length" class="blocker-list">
                <h4>Blocked by</h4>
                <button v-for="b in activeBlockers" :key="b.kind + b.ref_id" @click="openBlocker(b)">
                  <b>{{ b.kind === 'question' ? 'Open question' : b.ref_id }}</b>
                  <span>{{ b.kind === 'dependency' ? taskFromBoard(b.ref_id)?.title || b.reason : b.reason }}</span>
                </button>
              </section>
              <div v-if="latestResult || detailTask.commit || detailTask.verify_status || detailTask.verify_output" class="detail-outcome" aria-label="Task result summary">
                <div class="outcome-cell"><span>Outcome</span><b :class="['result-verdict', latestResult?.verdict || detailTask.status]">{{ latestResult ? latestResult.verdict : statusLabel(detailTask.status) }}</b></div>
                <div class="outcome-cell"><span>Attempts</span><b>{{ attemptLabel(detailTask.attempts) }}</b></div>
                <div class="outcome-cell"><span>Verification</span><b :class="['verify-state', detailTask.verify_status || 'none']">{{ statusLabel(detailTask.verify_status || 'not recorded') }}</b></div>
                <div class="outcome-cell"><span>Result</span><button v-if="detailTask.commit || results.length" type="button" class="link-btn" @click="setTab('result')">{{ detailTask.commit ? detailTask.commit.slice(0, 8) + ' · View result' : 'View result' }}</button><b v-else>Not recorded</b></div>
                <MarkdownMessage v-if="latestResult?.content" class="outcome-text" :text="latestResult.content.slice(0, 420)"/>
                <pre v-if="detailTask.verify_output" class="verify-preview">{{ detailTask.verify_output.slice(0, 400) }}</pre>
              </div>
              <div v-if="detailTask.failure_reason" class="task-alert">
                <TriangleAlert/>
                <div><b>Last attempt failed</b><p>{{ detailTask.failure_reason }}</p></div>
              </div>
              <section>
                <h4>Description</h4>
                <MarkdownMessage class="task-description" :text="detailTask.description || 'No description.'"/>
              </section>
              <details v-if="detailTask.context" class="task-context">
                <summary>Background / context</summary>
                <MarkdownMessage :text="detailTask.context"/>
              </details>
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
                  <div class="task-links"><button v-for="dep in detailTask.depends_on" :key="dep" class="task-link" :title="taskFromBoard(dep)?.title" @click="openRelatedTask(dep)">{{ dep }}<template v-if="taskFromBoard(dep)?.status"> · {{ statusLabel(taskFromBoard(dep).status) }}</template></button></div>
                </div>
                <div v-if="detailTask.write_scope?.length" class="kv"><span>Write scope</span><div class="task-links"><code v-for="path in detailTask.write_scope" :key="path">{{ path }}</code></div></div>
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
                <div><button v-if="taskTransitions(detailTask).includes('done')" class="btn primary" @click="move(detailTask, 'done')">Approve</button><button v-if="taskTransitions(detailTask).includes('ready')" class="btn ghost danger" @click="move(detailTask, 'ready')">Reject</button></div>
              </div>
              <div v-if="!results.length" class="empty-log">No result recorded yet.</div>
              <div v-else class="result-list">
                <article v-for="(r, idx) in results" :key="r.id" class="result-version">
                  <header>
                    <b>Result v{{ results.length - idx }}</b>
                    <span>Attempt #{{ r.attempt_no }}</span>
                    <span :class="['result-verdict', r.verdict]">{{ r.verdict }}</span>
                    <time>{{ formatTime(r.created_at) }}</time>
                    <button class="link-btn" :aria-pressed="sourceResults.has(r.id)" @click="sourceResults.delete(r.id) || sourceResults.add(r.id)">{{ sourceResults.has(r.id) ? 'Preview' : 'Source' }}</button>
                  </header>
                  <MarkdownMessage :source="sourceResults.has(r.id)" :text="r.content"/>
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
                <AppSelect v-if="attemptOptions.length" v-model="selectedAttemptValue" :options="attemptOptions" aria-label="Execution attempt" />
                <span class="log-count">{{ logs.length }} {{ logs.length === 1 ? 'entry' : 'entries' }}</span>
                <span v-if="liveLogs" class="log-live"><i></i>Live</span>
                <span v-else-if="attemptOptions.length" class="log-recorded">Recorded</span>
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
                      <span class="log-tool-status">{{ g.result ? (g.result.level === 'error' ? 'Failed' : 'Done') : 'Called' }}</span>
                      <span class="log-tool-time">{{ formatClock(g.call.created_at) }}</span>
                    </div>
                    <div v-if="g.result" class="log-tool-result">
                      <pre><code class="hljs" v-highlight="[g.result.content, g.lang]"></code></pre>
                    </div>
                  </div>
                  <div v-else :class="['log-entry', g.log.level, g.log.kind]">
                    <div class="log-head"><span>{{ formatClock(g.log.created_at) }}</span><b>{{ g.log.kind.replace('_',' ') }}</b></div>
                    <pre><code class="hljs" v-highlight="[g.log.content, detectLanguage('', '', g.log.content)]"></code></pre>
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
                    <MarkdownMessage :text="c.body"/>
                  </div>
                  <div v-if="!detail.comments?.length" class="muted">No comments yet.</div>
                </div>
                <div class="comment-box">
                  <textarea v-model="commentValue" aria-label="Comment" rows="2" placeholder="Write a comment…"></textarea>
                  <button class="btn" :disabled="commentBusy || !comment.trim()" @click="emit('comment')">{{ commentBusy ? 'Sending…' : 'Comment' }}</button>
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
</template>
