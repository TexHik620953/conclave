<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowUpRight, Check, ChevronDown, CircleHelp, CodeXml, Copy, FileText, FolderOpen, GitBranch, GitFork, Globe,
  RefreshCw, RotateCcw, Search, Sparkles, Terminal, Users, Wrench,
} from '@lucide/vue'
import Mark from './Mark.vue'
import MarkdownMessage from './MarkdownMessage.vue'
import QuestionPrompt from './QuestionPrompt.vue'
import ChatRecovery from './ChatRecovery.vue'
import TeamRunPanel from './TeamRunPanel.vue'
import {
  store, cancelRequest, continueChat, forkAt, loadOlderTranscript, openLogs, regenerate, sendToTeam, toast, conclaveAction,
} from '../store'
import { askFailure, askQuestions, askSummary, buildTurns, toolStateLabel, toolSummary } from '../chatTools'

const props = defineProps({
  team: Boolean,
  planning: Boolean,
  starters: { type: Array, default: () => [] },
  input: { type: String, default: '' },
  switching: Boolean,
  canRecoverTurn: Boolean,
  interrupted: Boolean,
  stopped: Boolean,
  forkPrompt: Boolean,
  lastMessage: { type: Object, default: null },
  run: { type: Object, default: null },
  conclave: { type: Object, default: null },
  reconcile: { type: Object, default: null },
  plan: { type: Object, default: null },
  taskSummary: { type: String, default: '' },
  atBottom: { type: Boolean, default: true },
  unread: { type: Boolean, default: false },
})
const emit = defineEmits(['starter', 'revert', 'preview', 'update:atBottom', 'update:unread'])

const scroller = ref(null)
const empty = computed(() => !store.chat.length && !props.run?.goal && !store.pendingQuestion && !store.transcriptLoading)
const liveSeconds = ref(0)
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
const elapsed = computed(() => store.busy ? liveSeconds.value : 0)
const waitingLong = computed(() => store.busy && elapsed.value > 45)
const liveInAssistant = computed(() => {
  const last = store.chat.at(-1)
  return store.busy && last?.kind === 'assistant' && last.streaming
})

const copied = ref(-1)
const sources = ref(new WeakSet())
function toggleSource(item) {
  if (!sources.value.delete(item)) sources.value.add(item)
}
let copyTimer
async function copyText(text, i) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = i
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = -1 }, 1600)
  } catch { toast('Clipboard unavailable. Select the text to copy it.', 'error') }
}

const turns = computed(() => buildTurns(store.chat))
function isLastTurn(t) { return t === turns.value.length - 1 }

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
let observedWidth = 0
let observedHeight = 0
function onScroll() {
  if (!scroller.value) return
  const el = scroller.value
  // A queued scroll can see the new layout before the resize callback has
  // restored the bottom position. Keep the previous follow state until then.
  if (el.clientWidth !== observedWidth || el.clientHeight !== observedHeight) return
  const atBottom = empty.value || el.scrollHeight - el.scrollTop - el.clientHeight < 80
  emit('update:atBottom', atBottom)
  if (atBottom) emit('update:unread', false)
}
function jumpBottom(smooth = true) {
  if (!scroller.value) return
  scroller.value.scrollTo({ top: scroller.value.scrollHeight, behavior: smooth ? 'smooth' : 'auto' })
  emit('update:atBottom', true)
  emit('update:unread', false)
}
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

watch(() => [store.chat.length, store.chat.at(-1)?.content, store.chat.at(-1)?.reasoning, store.phase, props.run?.phase, props.run?.tasks?.map(t => t.status).join(',')], async () => {
  await nextTick()
  stickThinkingToBottom()
  if (!scroller.value) return
  if (props.atBottom || empty.value) {
    scroller.value.scrollTop = empty.value ? 0 : scroller.value.scrollHeight
    emit('update:unread', false)
  } else {
    emit('update:unread', true)
  }
})
watch(() => store.pendingQuestion?.id, async id => {
  if (!id) return
  await nextTick()
  jumpBottom(false)
})
// A narrower viewport or a taller composer can push the latest message
// and plan actions below the fold. Preserve the position for history readers.
const resize = new ResizeObserver(() => {
  const el = scroller.value
  if (!el) return
  observedWidth = el.clientWidth
  observedHeight = el.clientHeight
  if (props.atBottom && !empty.value) el.scrollTop = el.scrollHeight
})
onMounted(async () => {
  await nextTick()
  if (scroller.value) {
    resize.observe(scroller.value)
    emit('update:atBottom', true)
    if (!empty.value) scroller.value.scrollTop = scroller.value.scrollHeight
  }
})
onBeforeUnmount(() => {
  resize.disconnect()
  clearTimeout(copyTimer)
  if (clock) clearInterval(clock)
})
defineExpose({ jumpBottom, scroller })
</script>

<template>
  <div ref="scroller" class="chat-scroll" @scroll="onScroll">
    <div v-if="empty" class="empty-state">
      <div class="empty-kicker">
        <Users v-if="team"/><Mark v-else/>
        <span>{{ store.workspace.project?.name }}</span>
      </div>
      <h2>{{ team ? 'What should the team tackle?' : planning ? 'What should we plan?' : 'What are we building?' }}</h2>
      <p class="empty-sub" v-if="team">Describe a goal. You approve the plan and decide which changes to apply.</p>
      <p class="empty-sub" v-else-if="planning">Explore the project in read-only mode. Switch to Act to make changes.</p>
      <p class="empty-sub" v-else>Ask a question, describe a change or start with a suggestion.</p>
      <div v-if="team" class="team-steps">
        <div><span>1</span><b>Review the plan</b><small>Check tasks and roles before starting.</small></div>
        <div><span>2</span><b>Follow the work</b><small>Track tasks on the <button @click="store.view = 'board'">Board</button> and answer <button @click="store.view = 'questions'">Questions</button>.</small></div>
        <div><span>3</span><b>Review changes</b><small>Inspect the diff and checks before applying.</small></div>
      </div>
      <div v-if="!team" class="starters">
        <button v-for="[icon, label, hint, text, planOnly] in starters" :key="label" :disabled="!!input.trim() || switching || store.busy" @click="emit('starter', { text, planOnly })">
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
        <div class="prompt-block">{{ turn.item.content }}</div>
        <div v-if="turn.item.messageIndex !== undefined" class="msg-actions user-actions">
          <button @click.stop="copyText(turn.item.content, turn.index)">
            <Check v-if="copied === turn.index"/><Copy v-else/>{{ copied === turn.index ? 'Copied' : 'Copy' }}
          </button>
          <button :disabled="store.busy" title="Move this prompt back to the input and remove it with later messages" @click.stop="emit('revert', { item: turn.item, index: turn.index })"><RotateCcw/>Revert</button>
          <button :disabled="store.busy" title="Start a new chat from this prompt" @click.stop="forkAt(turn.item.messageIndex)"><GitFork/>Fork</button>
          <button v-if="!team" :disabled="store.busy" title="Copy this prompt into an editable team draft" @click.stop="sendToTeam(turn.item.content)"><Users/>Send to Team</button>
        </div>
      </article>

      <article v-else class="msg assistant turn">
        <div class="assistant-avatar" aria-hidden="true">
          <Users v-if="team"/><Mark v-else/>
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
            <div v-if="m.streaming && !m.content && !m.reasoning && !conclave?.running" class="assistant-pending">
              <span class="spinner"></span>
              <span>{{ store.phase || 'thinking…' }}</span>
              <span class="elapsed">{{ elapsed }}s</span>
              <button v-if="waitingLong" class="cancel-request" @click="cancelRequest">Cancel</button>
            </div>
            <MarkdownMessage v-else-if="m.content" :text="m.content" :streaming="m.streaming" :source="sources.has(m)"/>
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
          <button v-if="!turn.answer.item.streaming" :aria-pressed="sources.has(turn.answer.item)" @click="toggleSource(turn.answer.item)">
            <CodeXml/>{{ sources.has(turn.answer.item) ? 'Preview' : 'Source' }}
          </button>
          <button :disabled="store.busy || store.compacting || turn.answer.item.messageIndex === undefined" title="Start a new chat from this answer" @click.stop="forkAt(turn.answer.item.messageIndex)"><GitFork/>Fork</button>
          <button v-if="!team" :disabled="store.busy" title="Copy this answer into an editable team draft" @click.stop="sendToTeam(turn.answer.item.content)"><Users/>Send to Team</button>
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
      @preview="emit('preview')"
    />
    <div v-if="store.busy && !conclave?.running && !liveInAssistant && !store.pendingQuestion" class="thinking" role="status">
      <span class="spinner"></span>
      <span class="thinking-phase">{{ store.phase || 'thinking…' }}</span>
      <span class="elapsed">{{ elapsed }}s</span>
      <span v-if="waitingLong" class="slow-note">provider is taking longer than usual</span>
      <button class="cancel-request" @click="cancelRequest">Cancel</button>
    </div>
  </div>
</template>
