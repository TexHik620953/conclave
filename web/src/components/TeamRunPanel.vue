<script setup>
import { computed } from 'vue'
import { ArrowUpRight, CircleCheck, CirclePause, CircleAlert, Users } from '@lucide/vue'
import { store } from '../store'

const props = defineProps({
  run: { type: Object, default: null },
  conclave: { type: Object, default: null },
  reconcile: { type: Object, default: null },
  plan: { type: Object, default: null },
  taskSummary: { type: String, default: '' },
})
const emit = defineEmits(['action', 'preview'])
function canAction(action) {
  const allowed = props.reconcile?.allowed_actions
  return !Array.isArray(allowed) || !allowed.length || allowed.includes(action)
}
const visible = computed(() => !!props.run && !!(props.run.goal || props.plan || props.conclave?.running || props.run.phase !== 'planning'))
const pending = computed(() => store.pendingTeamAction?.action)
const tasks = computed(() => props.run?.tasks || [])
const accepted = computed(() => tasks.value.filter(t => t.status === 'done').length)
const currentTasks = computed(() => {
  if (props.run?.phase === 'paused') return []
  return tasks.value.filter(t => ['running', 'review'].includes(t.status))
})
const showProgress = computed(() => tasks.value.length && ['running', 'reviewing', 'paused'].includes(props.run?.phase))
const showReason = computed(() => {
  const { reason, code } = props.reconcile || {}
  if (!reason || reason === props.run?.error) return false
  if (showProgress.value && ['running', 'review', 'paused'].includes(code)) return false
  return !['approval', 'finish', 'completed', 'cancelled'].includes(code)
})
function viewTasks() {
  store.openTaskId = ''
  store.boardFilter = ''
  store.boardRun = props.run.id
  store.view = 'board'
}
</script>

<template>
  <section v-if="visible" class="conclave-banner" aria-label="Team run" :data-phase="run.phase">
    <div class="conclave-status">
      <span class="conclave-orb" aria-hidden="true">
        <CircleCheck v-if="run.phase === 'completed'"/><CircleAlert v-else-if="run.phase === 'failed'"/>
        <CirclePause v-else-if="run.phase === 'paused'"/><Users v-else/>
      </span>
      <div class="conclave-status-text">
        <b>{{ plan ? 'Review plan' : 'Team run' }}</b>
        <small v-if="run.goal && !plan" :title="run.goal">{{ run.goal }}</small>
      </div>
      <span class="conclave-phase" role="status">{{ (run.phase || 'planning').replaceAll('_', ' ') }}</span>
    </div>
    <div v-if="plan" class="plan-box">
      <p>{{ plan.goal }}</p>
      <p v-if="plan.independent_branches || plan.available_slots || plan.sequential_review_stages" class="plan-stats">
        Branches: <b>{{ plan.independent_branches || 1 }}</b> · Worker slots: <b>{{ plan.available_slots || '—' }}</b> · Review stages: <b>{{ plan.sequential_review_stages || 1 }}</b>
      </p>
      <p v-if="plan.recommend_chat" class="plan-chat-hint">For a small change like this, Chat may be faster.</p>
      <div v-for="task in plan.tasks" :key="task.id" class="plan-task">
        <span>{{ task.id }}</span>
        <b>{{ task.title }}</b>
        <em>C{{ task.complexity || 3 }} · {{ task.worker }} · {{ conclave?.worker_access?.[task.worker] || 'unassigned' }}</em>
        <small v-if="task.write_scope?.length">Can edit: <code>{{ task.write_scope.join(', ') }}</code></small>
        <small v-if="task.depends_on?.length">After: {{ task.depends_on.join(', ') }}</small>
      </div>
      <details class="plan-access">
        <summary>Worker permissions</summary>
        Inspect reads files without a shell. Verify can run listed checks. Write can edit scoped files and use enabled tools.
      </details>
      <p class="plan-warning">Approve only trusted projects. Commands and checks run with your system access.</p>
    </div>
    <div v-if="showProgress" class="run-progress">
      <div class="run-progress-head">
        <strong role="status">{{ accepted }} of {{ tasks.length }} accepted</strong>
        <button type="button" class="link-btn" @click="viewTasks">View tasks<ArrowUpRight/></button>
      </div>
      <progress :max="tasks.length" :value="accepted" aria-label="Accepted tasks"/>
      <div v-for="task in currentTasks" :key="task.board_id || task.id" class="run-task">
        <small>{{ task.status === 'review' ? 'In review' : task.worker || 'Running' }} · {{ task.board_id || task.id }}</small>
        <div>{{ task.title }}</div>
      </div>
      <div v-if="run.phase === 'paused' && !run.error" class="muted">Resume to continue from the last saved step.</div>
    </div>
    <div v-if="run.phase === 'completed'" class="run-outcome" role="status" aria-live="polite">
      <span v-if="run.tasks?.length">{{ taskSummary }}</span>
      <span :class="['verify-state', run.integration_verify_status || 'none']">Integration checks: {{ run.integration_verify_status || 'not recorded' }}</span>
      <span v-if="run.integration_branch">Integration branch: <code>{{ run.integration_branch }}</code></span>
      <span v-if="run.applied_at">Applied: <code>{{ (run.applied_sha || '').slice(0, 8) }}</code></span>
      <span v-else>Changes not applied yet</span>
    </div>
    <div v-else-if="run.error && ['paused', 'failed'].includes(run.phase)" class="run-outcome" role="status">{{ run.error }}</div>
    <div v-else-if="run.phase === 'planning' && !conclave?.running" class="conclave-hint">
      The coordinator can draft tasks on the Board. Workers start after you approve the plan.
    </div>
    <div v-if="showReason" class="reconcile-note" role="status">{{ reconcile.reason }}</div>
    <div v-if="plan || conclave?.running || ['paused', 'failed'].includes(run.phase) || run.phase === 'completed'" class="banner-actions">
      <button v-if="plan && canAction('approve')" class="btn primary" :disabled="!!pending || store.busy || conclave?.busy" @click="emit('action', 'approve')">{{ pending === 'approve' ? 'Approving…' : (store.busy || conclave?.busy) ? 'Coordinator is finishing…' : `Approve & start (${plan.tasks?.length || 0})` }}</button>
      <button v-if="conclave?.running && canAction('pause')" class="btn" :disabled="!!pending" @click="emit('action', 'pause')">{{ pending === 'pause' ? 'Pausing…' : 'Pause run' }}</button>
      <button v-if="run.phase === 'paused' && canAction('resume')" class="btn primary" :disabled="!!pending" @click="emit('action', 'resume')">{{ pending === 'resume' ? 'Resuming…' : 'Resume run' }}</button>
      <button v-if="run.phase === 'failed' && canAction('retry_review')" class="btn" :disabled="!!pending || conclave?.busy" @click="emit('action', 'retry_review')">{{ pending === 'retry_review' ? 'Retrying…' : 'Retry review' }}</button>
      <button v-if="(run.phase === 'failed' || plan) && (tasks.length || plan?.tasks?.length)" class="btn ghost" @click="viewTasks">View tasks<ArrowUpRight/></button>
      <button v-if="(conclave?.running || run.phase === 'paused') && canAction('cancel')" class="btn ghost" :disabled="!!pending" @click="emit('action', 'cancel')">{{ pending === 'cancel' ? 'Cancelling…' : 'Cancel run' }}</button>
      <button v-if="run.phase === 'completed'" class="btn primary" :disabled="!!pending" @click="emit('preview')">Preview &amp; apply</button>
    </div>
  </section>
</template>
