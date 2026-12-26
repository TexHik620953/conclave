<script setup>
import { computed } from 'vue'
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
</script>

<template>
  <div v-if="visible" class="conclave-banner">
    <div class="conclave-status">
      <span class="conclave-orb">◆</span>
      <div class="conclave-status-text">
        <b>Team coordinator</b>
        <small v-if="run.goal">{{ run.goal }}</small>
      </div>
      <span class="conclave-phase" role="status" aria-live="polite">{{ conclave?.run?.phase || 'planning' }}</span>
    </div>
    <div v-if="plan" class="plan-box">
      <p>{{ plan.goal }}</p>
      <p v-if="plan.independent_branches || plan.available_slots || plan.sequential_review_stages" class="plan-stats">
        Independent branches: <b>{{ plan.independent_branches || 1 }}</b> · available slots: <b>{{ plan.available_slots || '—' }}</b> · sequential review stages: <b>{{ plan.sequential_review_stages || 1 }}</b>
      </p>
      <p v-if="plan.recommend_chat" class="plan-chat-hint">This is a small package. Chat is usually faster than a Team run; approving still runs it with Team.</p>
      <div v-for="task in plan.tasks" :key="task.id" class="plan-task">
        <span>{{ task.id }}</span><b>{{ task.title }}</b><em>C{{ task.complexity || 3 }} · {{ task.worker }} · {{ conclave?.worker_access?.[task.worker] || 'unassigned' }}</em>
      </div>
      <p>Inspect reads files without a shell. Verify can run listed checks. Write can edit scoped files and use enabled tools. Approve only trusted projects: checks and shell commands run with your system access.</p>
    </div>
    <div v-if="run.phase === 'completed'" class="run-outcome" role="status" aria-live="polite">
      <span v-if="run.tasks?.length">{{ taskSummary }}</span>
      <span :class="['verify-state', run.integration_verify_status || 'none']">Integration checks: {{ run.integration_verify_status || 'not recorded' }}</span>
      <span v-if="run.integration_branch">Integration branch: <code>{{ run.integration_branch }}</code></span>
      <span v-if="run.applied_at">Applied: <code>{{ (run.applied_sha || '').slice(0, 8) }}</code></span>
      <span v-else>Changes not applied yet</span>
    </div>
    <div v-else-if="run.error && ['paused', 'failed'].includes(run.phase)" class="run-outcome" role="status" aria-live="polite">{{ run.error }}</div>
    <div v-else-if="run.phase === 'planning' && !conclave?.running" class="conclave-hint">
      The coordinator can draft tasks on the Board. Workers start after you approve the plan.
    </div>
    <div v-if="reconcile?.reason && reconcile.reason !== run.error && !['review', 'finish', 'completed', 'cancelled'].includes(reconcile.code)" class="reconcile-note" role="status" aria-live="polite">{{ reconcile.reason }}</div>
    <div v-if="plan || conclave?.running || ['paused', 'failed'].includes(run.phase) || run.phase === 'completed'" class="banner-actions">
      <button v-if="plan && canAction('approve')" class="btn primary" :disabled="store.busy || conclave?.busy" @click="emit('action', 'approve')">{{ (store.busy || conclave?.busy) ? 'Coordinator is finishing…' : `Approve & start (${plan.tasks?.length || 0})` }}</button>
      <button v-if="conclave?.running && canAction('pause')" class="btn ghost" @click="emit('action', 'pause')">Pause run</button>
      <button v-if="conclave?.run?.phase === 'paused' && canAction('resume')" class="btn" @click="emit('action', 'resume')">Resume run</button>
      <button v-if="conclave?.run?.phase === 'failed' && canAction('retry_review')" class="btn" :disabled="conclave?.busy" @click="emit('action', 'retry_review')">Retry review</button>
      <button v-if="(conclave?.running || conclave?.run?.phase === 'paused') && canAction('cancel')" class="btn ghost" @click="emit('action', 'cancel')">Cancel run</button>
      <button v-if="run.phase === 'completed'" class="btn primary" @click="emit('preview')">Preview &amp; apply</button>
    </div>
  </div>
</template>
