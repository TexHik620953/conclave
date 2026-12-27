<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { FileCode2, GitPullRequest, ListChecks, Minimize2, RotateCcw } from '@lucide/vue'
import ChatComposer from './ChatComposer.vue'
import ChatTranscript from './ChatTranscript.vue'
import ApplyRunDialog from './ApplyRunDialog.vue'
import {
  store, chatDrafts, sendMessage, switchPlanOnly, compactSession, revertTo, toast, cancelRequest,
} from '../store'

const draftKey = computed(() => `${store.workspace?.id}:${store.state?.session?.id}:${store.state?.session?.mode}`)
const input = computed({
  get: () => chatDrafts.get(draftKey.value) || '',
  set: text => text ? chatDrafts.set(draftKey.value, text) : chatDrafts.delete(draftKey.value),
})
const composerRef = ref(null)
const transcriptRef = ref(null)
const applyRef = ref(null)
const revertDialog = ref(null)
const compactDialog = ref(null)
const confirmRevert = ref(null)
const confirmRevertText = ref('')
const atBottom = ref(true)
const unread = ref(false)
const team = computed(() => store.state?.session?.mode === 'conclave')
const planning = computed(() => !!store.state?.session?.plan_only)
const switching = ref(false)
const contextLimit = computed(() => store.state?.context_limit || 0)
const contextUsed = computed(() => store.state?.session?.context_tokens || 0)
const canCompact = computed(() => (store.state?.session?.message_count ?? store.transcriptTotal ?? 0) >= 4)
function requestCompact() {
  if (!canCompact.value) return toast('Compaction requires at least 4 messages.', 'error')
  if (!store.busy && !store.compacting) compactDialog.value.showModal()
}
async function setPlanning(value) {
  if (switching.value || store.busy || planning.value === value) return
  switching.value = true
  try { if (!await switchPlanOnly(value)) return false }
  finally { switching.value = false }
  composerRef.value?.focus()
}
const starters = [
  [FileCode2, 'Explore the code', 'How this project works', 'Explain how this project works. Start with the entry points and the most important files.'],
  [GitPullRequest, 'Review changes', 'Find bugs in uncommitted work', 'Review the current Git diff for bugs, regressions and missing tests.'],
  [ListChecks, 'Plan a feature', 'Break work into safe steps', 'Propose an implementation plan and tests for this feature: ', true],
]
async function draft(text, planOnly) {
  if (planOnly && !planning.value && await setPlanning(true) === false) return
  input.value = text
  nextTick(() => composerRef.value?.focus())
}
function focusComposer() { composerRef.value?.focus() }
function openRevert({ item }) {
  confirmRevert.value = item.messageIndex
  confirmRevertText.value = item.content
  revertDialog.value?.showModal()
}
async function confirmRevertToInput() {
  const index = confirmRevert.value
  const text = [confirmRevertText.value, input.value].filter(Boolean).join('\n\n')
  revertDialog.value?.close()
  if (!await revertTo(index, text)) return
  await nextTick()
  composerRef.value?.focus()
  requestAnimationFrame(() => composerRef.value?.focus())
}
onMounted(async () => {
  window.addEventListener('conclave-focus-composer', focusComposer)
  await nextTick()
  if (!store.chat.length && window.matchMedia('(min-width: 701px) and (pointer: fine)').matches) {
    composerRef.value?.focus()
  }
})
onBeforeUnmount(() => {
  window.removeEventListener('conclave-focus-composer', focusComposer)
})
async function submitMessage(text) {
  const key = draftKey.value
  transcriptRef.value?.jumpBottom(false)
  if (await sendMessage(text) === false) {
    const next = chatDrafts.get(key)
    chatDrafts.set(key, next ? `${text}\n\n${next}` : text)
  }
}

const conclave = computed(() => team.value ? store.conclave : null)
const reconcile = computed(() => team.value ? store.reconcile : null)
const run = computed(() => conclave.value?.run)
// After planning, the run owns recovery. Its last message may legitimately
// be a tool result (finish_run, submit_plan, review_results).
const canRecoverTurn = computed(() => !run.value?.phase || run.value.phase === 'planning')
const startsNextRun = computed(() => ['completed', 'cancelled', 'failed'].includes(run.value?.phase))
const taskSummary = computed(() => {
  const tasks = run.value?.tasks || []
  const count = status => tasks.filter(task => task.status === status).length
  const cancelled = count('cancelled')
  return `${count('done')} accepted` + (cancelled ? ` · ${cancelled} cancelled` : '')
})
const lastMessage = computed(() => store.transcriptMessages?.at(-1))
const stopped = computed(() => !team.value && store.state?.session?.cancelled)
const forkPrompt = computed(() => !team.value && store.state?.session?.truncated && lastMessage.value?.role === 'user')
const interrupted = computed(() => {
  const session = store.state?.session
  if (!session || store.busy || store.transcriptLoading || !canRecoverTurn.value) return false
  if (stopped.value || forkPrompt.value) return true
  if (session.cancelled || session.truncated) return false
  const last = lastMessage.value
  return !!last && (last.role !== 'assistant' || last.interrupted || !last.content?.trim())
})
const plan = computed(() => run.value?.phase === 'awaiting_approval' ? conclave.value?.pending_plan : null)
</script>

<template>
  <section class="chat-shell">
    <ChatTranscript
      ref="transcriptRef"
      v-model:at-bottom="atBottom"
      v-model:unread="unread"
      :team="team"
      :planning="planning"
      :starters="starters"
      :input="input"
      :switching="switching"
      :can-recover-turn="canRecoverTurn"
      :interrupted="interrupted"
      :stopped="stopped"
      :fork-prompt="forkPrompt"
      :last-message="lastMessage"
      :run="run"
      :conclave="conclave"
      :reconcile="reconcile"
      :plan="plan"
      :task-summary="taskSummary"
      @starter="({ text, planOnly }) => draft(text, planOnly)"
      @revert="openRevert"
      @preview="applyRef?.open()"
    />

    <ApplyRunDialog ref="applyRef"/>
    <dialog ref="compactDialog" class="history-dialog revert-dialog" aria-label="Compact conversation">
      <div>
        <header>
          <span class="dialog-icon"><Minimize2/></span>
          <div class="dialog-heading">
            <h2>Replace this conversation with a summary?</h2>
            <p>The original messages will be removed from this chat. Fork the last answer first to keep a separate copy.</p>
          </div>
        </header>
        <footer>
          <button class="btn" autofocus @click="compactDialog.close()">Cancel</button>
          <button class="btn primary" :disabled="store.busy || store.compacting" @click="compactDialog.close(); compactSession()">Replace with summary</button>
        </footer>
      </div>
    </dialog>
    <dialog ref="revertDialog" class="history-dialog revert-dialog" aria-label="Revert chat" @click.self="revertDialog.close()" @cancel.prevent="revertDialog.close()">
      <div>
        <header>
          <span class="dialog-icon warning"><RotateCcw/></span>
          <div class="dialog-heading">
            <h2>Revert to this prompt?</h2>
            <p>This prompt and all messages after it will be removed. Its text will be returned to the input field. File changes will stay in place.</p>
            <p v-if="input">Your current draft will follow the restored prompt.</p>
          </div>
        </header>
        <footer>
          <button class="btn" autofocus @click="revertDialog.close()">Cancel</button>
          <button class="btn danger" :disabled="store.busy" @click="confirmRevertToInput">Revert to input</button>
        </footer>
      </div>
    </dialog>

    <ChatComposer
      ref="composerRef"
      v-model="input"
      :team="team"
      :planning="planning"
      :switching="switching"
      :context-limit="contextLimit"
      :context-used="contextUsed"
      :can-compact="canCompact"
      :starts-next-run="startsNextRun"
      :at-bottom="atBottom"
      :unread="unread"
      @send="submitMessage"
      @compact="requestCompact"
      @set-planning="setPlanning"
      @cancel="cancelRequest"
      @jump-bottom="transcriptRef?.jumpBottom()"
    >
      <template #status><slot name="status"/></template>
      <slot/>
    </ChatComposer>
  </section>
</template>
