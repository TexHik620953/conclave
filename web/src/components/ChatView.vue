<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  AlertTriangle, ArrowDown, ArrowUp, ArrowUpRight, ChartNoAxesColumn, Check, ChevronDown, CircleHelp, Copy,
  Cpu, FileCode2, FileText, FolderOpen, GitBranch, GitFork, GitPullRequest, Globe, Kanban, ListChecks,
  Minimize2, PencilLine, Plus, RefreshCw, RotateCcw, Search, Sparkles, Terminal, Users, Wrench,
} from '@lucide/vue'
import Mark from './Mark.vue'
import MarkdownMessage from './MarkdownMessage.vue'
import QuestionPrompt from './QuestionPrompt.vue'
import AppDialog from './AppDialog.vue'
import ChatRecovery from './ChatRecovery.vue'
import ChatComposer from './ChatComposer.vue'
import TeamRunPanel from './TeamRunPanel.vue'
import { api } from '../api'
import {
  store, chatDrafts, applyPayload, sendMessage, sendToTeam, openSession, conclaveAction, cancelRequest, openLogs, revertTo, forkAt,
  regenerate, continueChat, modelErrorMessage, switchPlanOnly, compactSession, loadOlderTranscript, toast,
} from '../store'

const draftKey = computed(() => `${store.workspace?.id}:${store.state?.session?.id}:${store.state?.session?.mode}`)
const input = computed({
  get: () => chatDrafts.get(draftKey.value) || '',
  set: text => text ? chatDrafts.set(draftKey.value, text) : chatDrafts.delete(draftKey.value),
})
const composerRef = ref(null)
const revertDialog = ref(null)
const compactDialog = ref(null)
const confirmRevert = ref(null)
const confirmRevertText = ref('')
const team = computed(() => store.state?.session?.mode === 'conclave')
const planning = computed(() => !!store.state?.session?.plan_only)
const switching = ref(false)
const contextLimit = computed(() => store.state?.context_limit || 0)
const contextUsed = computed(() => store.state?.session?.context_tokens || 0)
const percent = computed(() => Math.min(100, Math.round(100 * contextUsed.value / (contextLimit.value || 1))))
const canCompact = computed(() => (store.state?.session?.message_count ?? store.transcriptTotal ?? 0) >= 4)
function requestCompact() {
  if (!canCompact.value) return toast('Compaction requires at least 4 messages.', 'error')
  if (!store.busy && !store.compacting) compactDialog.value.showModal()
}
const number = new Intl.NumberFormat('en-US')
const copied = ref(-1)
let copyTimer
async function copyText(text, i) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = i
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = -1 }, 1600)
  } catch { toast('Clipboard unavailable. Select the text to copy it.', 'error') }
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
const scroller = ref(null)
const liveSeconds = ref(0)
const atBottom = ref(true)
const unread = ref(false)
const activeActions = ref(-1)
const thinkingOpen = ref({})
const thinkingEls = ref({})
const thinkingAtBottom = ref({})
let clock = null
watch(() => store.busy, (busy) => {
  if (clock) { clearInterval(clock); clock = null }
  if (busy) {
    liveSeconds.value = 0
    clock = setInterval(() => { liveSeconds.value++ }, 1000)
  }
}, { immediate: true })
function focusComposer() { composerRef.value?.focus() }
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
  if (scroller.value) {
    atBottom.value = true
    scroller.value.scrollTop = scroller.value.scrollHeight
  }
  if (!store.chat.length && window.matchMedia('(min-width: 701px) and (pointer: fine)').matches) {
    composerRef.value?.focus()
  }
})
onBeforeUnmount(() => {
  clearTimeout(copyTimer)
  window.removeEventListener('conclave-focus-composer', focusComposer)
  if (clock) clearInterval(clock)
})
const elapsed = computed(() => store.busy ? liveSeconds.value : 0)
const waitingLong = computed(() => store.busy && elapsed.value > 45)
const liveInAssistant = computed(() => {
  const last = store.chat.at(-1)
  return store.busy && last?.kind === 'assistant' && last.streaming
})
async function submitMessage(text) {
  const key = draftKey.value
  jumpBottom(false)
  if (await sendMessage(text) === false) {
    const next = chatDrafts.get(key)
    chatDrafts.set(key, next ? `${text}\n\n${next}` : text)
  }
}
watch(() => [store.chat.length, store.chat.at(-1)?.content, store.chat.at(-1)?.reasoning, store.phase], async () => {
  await nextTick()
  stickThinkingToBottom()
  if (!scroller.value) return
  if (atBottom.value) {
    scroller.value.scrollTop = scroller.value.scrollHeight
    unread.value = false
  } else {
    unread.value = true
  }
})

async function loadOlder() {
  const el = scroller.value
  if (!el || !store.transcriptHasOlder || store.transcriptLoadingOlder || store.transcriptLoading) return
  const previousHeight = el.scrollHeight
  const previousTop = el.scrollTop
  if (await loadOlderTranscript()) {
    await nextTick()
    if (scroller.value) scroller.value.scrollTop = scroller.value.scrollHeight - previousHeight + previousTop
  }
}
function onScroll() {
  if (!scroller.value) return
  const el = scroller.value
  atBottom.value = el.scrollHeight - el.scrollTop - el.clientHeight < 80
  if (atBottom.value) unread.value = false
}
function jumpBottom(smooth = true) {
  if (!scroller.value) return
  scroller.value.scrollTo({ top: scroller.value.scrollHeight, behavior: smooth ? 'smooth' : 'auto' })
  atBottom.value = true
  unread.value = false
}
watch(() => store.pendingQuestion?.id, async id => {
  if (!id) return
  await nextTick()
  jumpBottom(false)
})
function toggleActions(i) { activeActions.value = activeActions.value === i ? -1 : i }
function toggleThinking(i) {
  thinkingOpen.value[i] = !thinkingOpen.value[i]
  if (thinkingOpen.value[i]) {
    thinkingAtBottom.value[i] = true
    nextTick(() => stickThinkingToBottom())
  }
}
function setThinkingRef(i, el) {
  if (el) thinkingEls.value[i] = el
  else delete thinkingEls.value[i]
}
function onThinkingScroll(i, event) {
  const el = event.target
  thinkingAtBottom.value[i] = el.scrollHeight - el.scrollTop - el.clientHeight < 16
}
function stickThinkingToBottom() {
  for (const [key, el] of Object.entries(thinkingEls.value)) {
    const i = Number(key)
    if (!thinkingOpen.value[i] || thinkingAtBottom.value[i] === false) continue
    el.scrollTop = el.scrollHeight
  }
}
function parseToolJson(raw) {
  if (!raw) return null
  try {
    const value = JSON.parse(raw)
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null
  } catch { return null }
}
function askSummary(raw) {
  const args = parseToolJson(raw) || {}
  const questions = Array.isArray(args.questions) ? args.questions : []
  const text = args.title || questions[0]?.text || args.agent_context || ''
  return questions.length > 1 ? `${questions.length} questions · ${text}` : text
}
function askQuestions(item) {
  const args = parseToolJson(item.args) || {}
  const answers = parseToolJson(item.content) || {}
  const asked = Array.isArray(args.questions) ? args.questions : []
  const ids = [...new Set([...asked.map(q => q.id).filter(Boolean), ...Object.keys(answers)])]
  return ids.map(id => {
    const question = asked.find(q => q.id === id) || {}
    const answer = answers[id] && typeof answers[id] === 'object' ? answers[id] : {}
    const options = Array.isArray(answer.options) && answer.options.length ? answer.options : (Array.isArray(question.options) ? question.options : [])
    const selected = Array.isArray(answer.selected) ? answer.selected : (Array.isArray(question.selected) ? question.selected : [])
    const custom = answer.custom_text || question.custom_text || ''
    const values = selected.map(optId => options.find(opt => opt.id === optId)?.label || optId)
    if (custom) values.push(custom)
    return { id, text: answer.text || question.text || id, answer: values.filter(Boolean).join(', ') }
  })
}
function askFailure(raw) {
  const text = String(raw || '').trim()
  if (!text || /context canceled|context cancelled/i.test(text)) return 'Question cancelled'
  return text.replace(/^ERROR:\s*/i, '')
}
function toolSummary(name, raw) {
  let args = {}
  try { args = JSON.parse(raw || '{}') } catch {}
  if (name === 'ask_user') return askSummary(raw)
  if (name === 'read_file' || name === 'write_file' || name === 'edit_file' || name === 'list_dir') return args.path || ''
  if (name === 'shell' || name === 'shell_background') return args.command || ''
  if (name === 'grep') return [args.pattern, args.path].filter(Boolean).join(' · ')
  if (name === 'glob') return args.pattern || ''
  if (name === 'git') return args.args || ''
  if (args.path) return args.path
  if (args.command) return args.command
  const first = Object.entries(args).find(([, v]) => typeof v === 'string' && v)
  return first ? String(first[1]) : ''
}
function toolIcon(name) {
  if (name === 'read_file' || name === 'write_file' || name === 'edit_file') return FileText
  if (name === 'list_dir') return FolderOpen
  if (name === 'shell' || name === 'shell_background') return Terminal
  if (name === 'grep' || name === 'glob') return Search
  if (name === 'git') return GitBranch
  if (name === 'ask_user') return CircleHelp
  if (/(web|fetch|http|url|search)/i.test(name)) return Globe
  return Wrench
}
function toolStateLabel(status) {
  if (status === 'running') return 'Running'
  if (status === 'failed') return 'Failed'
  return 'Done'
}
// After a reload mid-question the in-flight tool call is not in the saved
// transcript yet; rebuild its assistant row from the pending question.
const hasLiveAskTool = computed(() => store.chat.some(m => m.kind === 'tool' && m.name === 'ask_user' && m.status === 'running'))
const pendingAskTitle = computed(() => {
  const q = store.pendingQuestion
  if (!q) return ''
  return toolSummary('ask_user', JSON.stringify({
    title: q.title, category: q.category, questions: q.questions || [], agent_context: q.agent_context || '',
  }))
})

// One visual turn per uninterrupted assistant/tool sequence. A single turn can
// contain reasoning, tool calls and the final answer without repeating avatars.
const turns = computed(() => {
  const out = []
  let turn = null
  const flush = () => {
    if (!turn) return
    for (let j = turn.entries.length - 1; j >= 0; j--) {
      const entry = turn.entries[j]
      if (entry.item.kind === 'assistant' && entry.item.content) { turn.answer = entry; break }
    }
  }
  store.chat.forEach((m, index) => {
    if (m.kind === 'user') {
      flush()
      turn = null
      out.push({ kind: 'user', item: m, index, key: 'user-' + (m.messageIndex ?? index) })
      return
    }
    if (!turn) {
      turn = { kind: 'assistant', entries: [], answer: null, key: 'assistant-' + (m.messageIndex ?? index) }
      out.push(turn)
    }
    turn.entries.push({ item: m, index })
  })
  flush()
  return out
})
function isLastTurn(t) { return t === turns.value.length - 1 }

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
const plan = computed(() => run.value?.phase === 'awaiting_approval' && conclave.value?.pending_plan)

const applyOpen = ref(false)
const applyLoading = ref(false)
const applyBusy = ref(false)
const applyError = ref('')
const applyPreview = ref(null)
const acceptUnverified = ref(false)
async function loadApplyPreview() {
  applyLoading.value = true
  applyError.value = ''
  try {
    const data = await api.conclavePreview(store.workspace.id, run.value?.id)
    applyPreview.value = data.preview
  } catch (e) {
    applyError.value = e.message
  } finally {
    applyLoading.value = false
  }
}
async function openApplyPreview() {
  applyPreview.value = null
  acceptUnverified.value = false
  applyOpen.value = true
  await loadApplyPreview()
}
async function reverifyApply() {
  applyBusy.value = true
  applyError.value = ''
  try {
    await conclaveAction('reverify')
    await loadApplyPreview()
  } finally {
    applyBusy.value = false
  }
}
async function confirmApply() {
  const preview = applyPreview.value
  if (!preview || applyBusy.value) return
  applyBusy.value = true
  applyError.value = ''
  try {
    const data = await api.conclaveApply(store.workspace.id, {
      run_id: preview.run_id,
      expected_target_sha: preview.target_sha,
      expected_integration_sha: preview.integration_sha,
      accept_unverified: acceptUnverified.value,
    })
    applyPayload(data, false)
    applyPreview.value = data.preview || null
    toast('Changes applied to ' + (preview.target_branch || 'target branch'))
    applyOpen.value = false
  } catch (e) {
    applyError.value = e.message
    if (e.status === 409) await loadApplyPreview()
  } finally {
    applyBusy.value = false
  }
}
</script>

<template>
  <section class="chat-shell">
    <div ref="scroller" class="chat-scroll" @scroll="onScroll">
      <div v-if="!store.chat.length" class="empty-state">
        <div class="empty-mark"><Users v-if="team"/><Mark v-else/></div>
        <span class="empty-kicker">
          {{ team ? 'Team session' : planning ? 'Plan mode' : 'Chat' }}
          <i>·</i>
          {{ store.workspace.project?.name }}
        </span>
        <h2>{{ team ? 'What should the team tackle?' : planning ? 'What should we plan?' : 'What are we building?' }}</h2>
        <p class="empty-sub" v-if="team">Describe a goal. Review the plan before the team starts work.</p>
        <p class="empty-sub" v-else-if="planning">Outline the change first. Nothing is edited until you switch to Act and send.</p>
        <p class="empty-sub" v-else>Ask about the codebase, describe a change, or let the agent run a task in <strong>{{ store.workspace.project?.name }}</strong>.</p>
        <div v-if="team" class="team-steps">
          <div><span>1</span><b>Describe the goal</b><small>Say what outcome you need.</small></div>
          <div><span>2</span><b>Review the plan</b><small>Nothing starts until you approve it.</small></div>
          <div><span>3</span><b>Track the work</b><small>Tasks land on the Board.</small></div>
        </div>
        <p v-if="team" class="team-flow">Plans become tasks on the <button @click="store.view = 'board'">Board</button>; decisions arrive in <button @click="store.view = 'questions'">Questions</button>.</p>
        <div v-if="!team" class="starters">
          <button v-for="[icon, label, hint, text, planOnly] in starters" :key="label" :disabled="!!input.trim() || switching || store.busy" @click="draft(text, planOnly)">
            <span class="starter-icon"><component :is="icon"/></span>
            <span class="starter-copy"><b>{{ label }}</b><small>{{ hint }}</small></span>
            <ArrowUpRight class="starter-arrow"/>
          </button>
        </div>
      </div>

      <div v-if="store.transcriptHasOlder" class="load-older-row">
        <button class="btn ghost small" :disabled="store.transcriptLoadingOlder" @click="loadOlder">{{ store.transcriptLoadingOlder ? 'Loading earlier messages…' : 'Load earlier messages' }}</button>
      </div>
      <template v-for="(turn, t) in turns" :key="turn.key">
        <article v-if="turn.kind === 'user'" class="msg user">
          <div class="prompt-block" @click="toggleActions(turn.index)">{{ turn.item.content }}</div>
          <div v-if="turn.item.messageIndex !== undefined" :class="['msg-actions', 'user-actions', { visible: activeActions === turn.index }]">
            <button @click.stop="copyText(turn.item.content, turn.index)">
              <Check v-if="copied === turn.index"/><Copy v-else/>{{ copied === turn.index ? 'Copied' : 'Copy' }}
            </button>
            <button :disabled="store.busy" title="Move this prompt back to the input and remove it with later messages" @click.stop="confirmRevert = turn.item.messageIndex; confirmRevertText = turn.item.content; revertDialog.showModal()"><RotateCcw/>Revert</button>
            <button :disabled="store.busy" title="Start a new chat from this prompt" @click.stop="forkAt(turn.item.messageIndex)"><GitFork/>Fork</button>
            <button v-if="!team" :disabled="store.busy" title="Copy this prompt into an editable team draft" @click.stop="sendToTeam(turn.item.content)"><Users/>Send to Team</button>
          </div>
        </article>

        <article v-else class="msg assistant turn">
          <div class="assistant-avatar" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="M18.2 7.8A7.2 7.2 0 1 0 18.2 16.2"/></svg>
          </div>
          <template v-for="{ item: m, index: i } in turn.entries" :key="m.id || m.messageIndex || i">
            <div v-if="m.kind === 'assistant'" class="turn-part assistant-part">
              <div v-if="m.reasoning" :class="['thinking-block', { live: m.streaming && !m.content }]">
                <button class="thinking-head" :aria-expanded="!!thinkingOpen[i]" @click="toggleThinking(i)">
                  <Sparkles/>
                  <span class="thinking-label">Thinking</span>
                  <span v-if="m.streaming && !m.content" class="thinking-live">in progress</span>
                  <ChevronDown class="thinking-chevron"/>
                </button>
                <pre :ref="el => setThinkingRef(i, el)" :class="['thinking-body', { collapsed: !thinkingOpen[i] }]" @scroll="onThinkingScroll(i, $event)">{{ m.reasoning }}</pre>
              </div>
              <div v-if="m.streaming && !m.content && !m.reasoning" class="assistant-pending">
                <span class="spinner"></span>
                <span>{{ store.phase || 'thinking…' }}</span>
                <span class="elapsed">{{ elapsed }}s</span>
                <button v-if="waitingLong" class="cancel-request" @click="cancelRequest">Cancel</button>
              </div>
              <MarkdownMessage v-else-if="m.content" :text="m.content" :streaming="m.streaming"/>
              <span v-if="m.streaming && m.content" class="caret" aria-hidden="true"></span>
            </div>
            <details v-else-if="m.kind === 'tool'" :class="['tool-card', m.status, { 'ask-tool': m.name === 'ask_user' }]" :open="m.status === 'running' && m.name !== 'ask_user'">
              <summary>
                <span class="tool-icon"><component :is="toolIcon(m.name)"/></span>
                <span class="tool-name">{{ m.name }}</span>
                <span v-if="m.batchId" class="tool-batch">batch</span>
                <span class="tool-args">{{ toolSummary(m.name, m.args) }}</span>
                <span class="tool-state"><span class="tool-dot" :class="m.status"></span><span class="tool-status">{{ toolStateLabel(m.status) }}</span></span>
                <ChevronDown class="tool-chevron"/>
              </summary>
              <template v-if="m.name === 'ask_user'">
                <div class="ask-tool-body">
                  <p v-if="m.status === 'running'" class="ask-tool-note">Waiting for your answer…</p>
                  <p v-else-if="m.status === 'failed'" class="ask-tool-note failed">{{ askFailure(m.content) }}</p>
                  <template v-else>
                    <div v-for="q in askQuestions(m)" :key="q.id" class="ask-tool-item">
                      <span class="ask-badge q">Q</span>
                      <p>{{ q.text }}</p>
                      <span class="ask-badge a">A</span>
                      <p class="ask-answer">{{ q.answer || 'No answer' }}</p>
                    </div>
                    <pre v-if="!askQuestions(m).length && m.content" class="ask-tool-fallback">{{ m.content }}</pre>
                    <p v-if="!askQuestions(m).length && !m.content" class="ask-tool-note">Answered.</p>
                  </template>
                </div>
              </template>
              <template v-else>
                <pre v-if="m.content">{{ m.content }}</pre>
                <pre v-else class="tool-empty">{{ m.status === 'running' ? 'Running…' : 'No output' }}</pre>
              </template>
            </details>
          </template>
          <div v-if="turn.answer" class="msg-actions assistant-actions">
            <button @click="copyText(turn.answer.item.content, turn.answer.index)">
              <Check v-if="copied === turn.answer.index"/><Copy v-else/>{{ copied === turn.answer.index ? 'Copied' : 'Copy' }}
            </button>
            <button :disabled="store.busy || store.compacting || turn.answer.item.messageIndex === undefined" title="Start a new chat from this answer" @click.stop="forkAt(turn.answer.item.messageIndex)"><GitFork/>Fork</button>
            <button v-if="!team" :disabled="store.busy" title="Copy this answer into an editable team draft" @click="sendToTeam(turn.answer.item.content)"><Users/>Send to Team</button>
            <button v-if="canRecoverTurn && isLastTurn(t) && turn.answer.item.messageIndex > 0 && lastMessage?.role === 'assistant' && !interrupted && !store.lastError" :disabled="store.busy || store.compacting" @click.stop="regenerate(turn.answer.item.messageIndex)"><RefreshCw/>Regenerate</button>
          </div>
        </article>
      </template>

      <article v-if="store.pendingQuestion && !hasLiveAskTool" class="msg assistant turn pending-ask-turn">
        <div class="assistant-avatar" aria-hidden="true">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="M18.2 7.8A7.2 7.2 0 1 0 18.2 16.2"/></svg>
        </div>
        <details class="tool-card running ask-tool">
          <summary>
            <span class="tool-icon"><CircleHelp/></span>
            <span class="tool-name">ask_user</span>
            <span class="tool-args">{{ pendingAskTitle }}</span>
            <span class="tool-state"><span class="tool-dot running"></span><span class="tool-status">Running</span></span>
            <ChevronDown class="tool-chevron"/>
          </summary>
          <div class="ask-tool-body"><p class="ask-tool-note">Waiting for your answer…</p></div>
        </details>
      </article>
      <QuestionPrompt v-if="store.pendingQuestion" :key="store.pendingQuestion.id" :set="store.pendingQuestion"/>

      <ChatRecovery
        :last-error="store.lastError"
        :interrupted="interrupted"
        :stopped="stopped"
        :fork-prompt="forkPrompt"
        :last-message="lastMessage"
        :can-recover-turn="canRecoverTurn"
        @continue="continueChat"
        @retry="regenerate()"
        @logs="openLogs"
        @dismiss="store.lastError = ''"
      />

      <TeamRunPanel
        :run="run"
        :conclave="conclave"
        :reconcile="reconcile"
        :plan="plan"
        :task-summary="taskSummary"
        @action="conclaveAction"
        @preview="openApplyPreview"
      />
      <div v-if="store.busy && !liveInAssistant && !store.pendingQuestion" class="thinking" role="status">
        <span class="spinner"></span>
        <span class="thinking-phase">{{ store.phase || 'thinking…' }}</span>
        <span class="elapsed">{{ elapsed }}s</span>
        <span v-if="waitingLong" class="slow-note">provider is taking longer than usual</span>
        <button class="cancel-request" @click="cancelRequest">Cancel</button>
      </div>
    </div>

    <AppDialog :open="applyOpen" panel-class="apply-dialog" title-id="apply-preview-title" fallback-focus=".model-btn" @close="applyOpen = false">
      <header class="modal-head">
        <div>
          <span class="modal-eyebrow">Apply Team run</span>
          <h3 id="apply-preview-title">Review changes before applying</h3>
          <p>Merge the integration branch into the target branch with the exact SHA shown below.</p>
        </div>
        <button type="button" class="modal-close" aria-label="Close apply preview" @click="applyOpen = false">×</button>
      </header>
      <div class="apply-body">
        <div v-if="applyLoading" class="apply-note" role="status"><span class="spinner"></span> Loading preview…</div>
        <div v-if="applyError" class="task-alert" role="alert"><AlertTriangle/><div><b>Apply preview failed</b><p>{{ applyError }}</p></div></div>
        <template v-if="applyPreview">
          <dl class="apply-summary">
            <div><dt>Target</dt><dd>{{ applyPreview.target_branch || 'current branch' }} · <code>{{ (applyPreview.target_sha || '').slice(0, 12) }}</code></dd></div>
            <div><dt>Integration</dt><dd>{{ applyPreview.integration_branch }} · <code>{{ (applyPreview.integration_sha || '').slice(0, 12) }}</code></dd></div>
            <div><dt>Verification</dt><dd><span :class="['verify-badge', applyPreview.verification_status || 'none']">{{ applyPreview.verification_status || 'not recorded' }}</span></dd></div>
            <div><dt>Application</dt><dd>{{ applyPreview.application_status.replaceAll('_', ' ') }}<template v-if="applyPreview.applied_sha"> · <code>{{ applyPreview.applied_sha.slice(0, 8) }}</code></template></dd></div>
          </dl>
          <div v-if="applyPreview.reason" :class="['apply-reason', { blocked: !applyPreview.can_apply && !applyPreview.already_applied }]">{{ applyPreview.reason }}</div>
          <div v-for="warning in applyPreview.warnings || []" :key="warning" class="apply-warning">{{ warning }}</div>
          <section v-if="applyPreview.conflicts?.length" class="apply-section">
            <h4>Conflicts</h4>
            <ul class="apply-files conflicts"><li v-for="file in applyPreview.conflicts" :key="file"><code>{{ file }}</code></li></ul>
          </section>
          <section v-if="applyPreview.files?.length" class="apply-section">
            <h4>Files changed ({{ applyPreview.files.length }})</h4>
            <ul class="apply-files"><li v-for="file in applyPreview.files" :key="file"><code>{{ file }}</code></li></ul>
          </section>
          <section v-if="applyPreview.verification" class="apply-section apply-evidence">
            <h4>Verification evidence</h4>
            <p v-if="applyPreview.verification.requested_checks?.length"><b>Requested:</b> {{ applyPreview.verification.requested_checks.join('; ') }}</p>
            <ul v-if="applyPreview.verification.executed_checks?.length">
              <li v-for="(check, i) in applyPreview.verification.executed_checks" :key="i"><code>{{ check.command }}</code> · exit {{ check.timed_out ? 'timeout' : check.exit_code }}</li>
            </ul>
            <p v-if="applyPreview.verification.manual_evidence?.length"><b>Manual evidence:</b> {{ applyPreview.verification.manual_evidence.join('; ') }}</p>
          </section>
          <section v-if="applyPreview.diff" class="apply-section">
            <h4>Diff</h4>
            <pre class="apply-diff">{{ applyPreview.diff }}</pre>
          </section>
        </template>
      </div>
      <footer class="modal-footer">
        <span class="form-tip">
          <template v-if="applyPreview?.requires_unverified_confirmation && applyPreview?.can_apply">
            <label class="apply-confirm"><input v-model="acceptUnverified" type="checkbox"/> Apply without passed deterministic checks</label>
          </template>
          <template v-else-if="applyPreview?.already_applied">This run is already merged into the target branch.</template>
          <template v-else>Repeated apply is safe; user worktree changes are never overwritten.</template>
        </span>
        <div>
          <button v-if="applyPreview?.needs_reverification" type="button" class="btn" :disabled="applyBusy || applyLoading" @click="reverifyApply">{{ applyBusy ? 'Verifying…' : 'Reverify merged result' }}</button>
          <button v-if="applyPreview?.can_apply" type="button" class="btn primary" :disabled="applyBusy || applyLoading || (applyPreview.requires_unverified_confirmation && !acceptUnverified)" @click="confirmApply">{{ applyBusy ? 'Applying…' : 'Apply changes' }}</button>
          <button type="button" class="btn ghost" @click="applyOpen = false">Close</button>
        </div>
      </footer>
    </AppDialog>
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
      @jump-bottom="jumpBottom()"
    >
      <template #status><slot name="status"/></template>
      <slot/>
    </ChatComposer>  </section>
</template>
