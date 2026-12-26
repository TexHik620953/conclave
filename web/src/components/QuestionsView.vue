<script setup>
import { ChevronRight, CircleCheck } from '@lucide/vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { openSession, readSignal, store, toast } from '../store'
import { modeLabel, titleOf } from '../conversations'

const sets = ref([])
const loading = ref(false)
const loaded = ref(false)
const error = ref('')
const open = computed(() => store.openQuestionId)
const answers = reactive({})
const deleteArmed = ref('')
const submitting = ref('')
let refreshTimer = null
let deleteTimer = null
let pendingReload = false

const columns = [
  { key: 'needs_answer', label: 'Needs your answer', hint: 'waiting for you' },
  { key: 'master_review', label: 'Coordinator deciding', hint: 'AI is handling it' },
  { key: 'answered_me', label: 'Answered by me', hint: 'resolved' },
  { key: 'answered_ai', label: 'Answered by AI', hint: 'resolved automatically' },
]

let request = 0
function scheduleRefresh() {
  clearTimeout(refreshTimer)
  if (document.hidden) return
  refreshTimer = setTimeout(() => { if (!document.hidden) load(true) }, 250)
}
function onVisibility() {
  if (!document.hidden) load(true)
}
onMounted(() => {
  load()
  document.addEventListener('visibilitychange', onVisibility)
})
onBeforeUnmount(() => {
  request++
  clearTimeout(refreshTimer)
  clearTimeout(deleteTimer)
  document.removeEventListener('visibilitychange', onVisibility)
})
watch(() => store.questionsRevision, scheduleRefresh)
watch(() => store.resyncRevision, scheduleRefresh)
watch(() => store.openQuestionId, focusRequested)

function ensureAnswers(set) {
  for (const q of set.questions || []) answers[q.id] ??= { selected: [], custom_text: '' }
}
function focusRequested() {
  const id = store.openQuestionId
  if (!id) return
  const set = sets.value.find(s => s.id === id)
  if (!set) {
    if (loading.value) return
    store.openQuestionId = ''
    toast('Question not found.', 'error')
    return
  }
  ensureAnswers(set)
  nextTick(() => document.getElementById(`question-${id}`)?.scrollIntoView({ block: 'nearest', inline: 'nearest' }))
}

async function load(silent = false) {
  if (!store.workspace) return
  if (loading.value) {
    if (silent) pendingReload = true
    return
  }
  const version = ++request
  if (!silent) {
    loading.value = true
    error.value = ''
  }
  let success = false
  try {
    const data = await api.questions(store.workspace.id, '', { signal: readSignal() })
    if (version !== request) return
    sets.value = data.questions || []
    for (const set of sets.value) ensureAnswers(set)
    error.value = ''
    store.stale.questions = false
    success = true
  } catch (e) {
    if (version !== request) return
    store.stale.questions = true
    if (!silent) error.value = e.message
  } finally {
    if (version === request) {
      if (!silent) loading.value = false
      loaded.value = true
      if (success) focusRequested()
      if (pendingReload) {
        pendingReload = false
        if (!document.hidden) setTimeout(() => load(true), 0)
      }
    }
  }
}

function sourceSession(set) {
  return set.session_id ? store.sessions.find(s => s.id === set.session_id) : null
}
async function openConversation(set) {
  if (await openSession(set.session_id, sourceMode(set))) store.view = 'chat'
}
function sourceMode(set) {
  const s = sourceSession(set)
  if (s?.has_team && (set.agent_id === 'master' || set.agent_id === 'master-review' || set.task_id)) return 'conclave'
  if (s?.has_chat && set.agent_id === 'main') return 'build'
  return s?.mode
}
function openTask(set) {
  store.openTaskId = set.task_id
  store.view = 'board'
}
function answeredByAI(set) {
  const by = String(set.answered_by || '').toLowerCase()
  return !!by && by !== 'human' && by !== 'user'
}
function columnOf(set) {
  if (set.status === 'answered') return answeredByAI(set) ? 'answered_ai' : 'answered_me'
  if (set.status === 'pending_master') return 'master_review'
  return 'needs_answer'
}
function setsFor(key) {
  return sets.value.filter(set => columnOf(set) === key)
}
function answeredLabel(set) {
  if (!set.status || set.status !== 'answered') return statusLabel(set.status)
  return answeredByAI(set) ? 'Answered by AI' : 'Answered by me'
}
function toggleSet(set) {
  if (open.value === set.id) {
    store.openQuestionId = ''
    return
  }
  ensureAnswers(set)
  store.openQuestionId = set.id
}
function choose(q, opt, checked) {
  const a = answers[q.id] || (answers[q.id] = { selected: [], custom_text: '' })
  if (q.type === 'multiple') {
    a.selected = checked ? [...a.selected, opt.id] : a.selected.filter(x => x !== opt.id)
  } else {
    a.selected = [opt.id]
  }
}
function missingRequired(set) {
  return (set.questions || []).some(q => q.required && !(answers[q.id]?.selected?.length || answers[q.id]?.custom_text?.trim()))
}
async function removeSet(set) {
  if (deleteArmed.value !== set.id) {
    deleteArmed.value = set.id
    clearTimeout(deleteTimer)
    deleteTimer = setTimeout(() => { deleteArmed.value = '' }, 4000)
    return
  }
  deleteArmed.value = ''
  clearTimeout(deleteTimer)
  try {
    await api.deleteQuestion(store.workspace.id, set.id)
    if (open.value === set.id) store.openQuestionId = ''
    await load()
    toast('Question deleted')
  } catch (e) { toast(e.message, 'error') }
}
async function submit(set) {
  if (submitting.value || missingRequired(set)) return
  const payload = {}
  for (const q of set.questions) {
    const a = answers[q.id] || { selected: [], custom_text: '' }
    payload[q.id] = { id: q.id, selected: a.selected || [], custom_text: a.custom_text || '' }
  }
  submitting.value = set.id
  try {
    await api.answerQuestions(store.workspace.id, set.id, payload)
    toast('Answers submitted')
    store.openQuestionId = ''
    for (const q of set.questions) delete answers[q.id]
    await load()
  } catch (e) { toast(e.message, 'error') }
  finally { submitting.value = '' }
}
function answerText(q) {
  const selected = (q.options || []).filter(opt => (q.selected || []).includes(opt.id)).map(opt => opt.label)
  if (q.custom_text) selected.push(q.custom_text)
  return selected.filter(Boolean).join(', ') || 'No answer'
}
function statusLabel(s) {
  return ({ pending_human: 'Needs your answer', pending_answer: 'Waiting for you', pending_master: 'Coordinator deciding', answered: 'Resolved' })[s] || s
}
function dateLabel(value) {
  return value ? new Date(value).toLocaleString() : ''
}
function when(value) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  const seconds = Math.max(0, Math.round((Date.now() - date.getTime()) / 1000))
  if (seconds < 60) return 'just now'
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.round(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.round(hours / 24)
  if (days < 7) return `${days}d ago`
  return date.toLocaleDateString()
}
const total = computed(() => sets.value.length)
const openCount = computed(() => sets.value.filter(s => columnOf(s) === 'needs_answer' || columnOf(s) === 'master_review').length)
</script>

<template>
  <section class="questions-shell">
    <header class="page-head">
      <div><h2>Questions</h2><p>Questions from background workers and tasks · {{ openCount }} open · {{ total }} total</p></div>
      <span :class="['agents-live', { offline: !!error }]"><i></i>{{ error ? 'Reconnecting' : 'Live' }}</span>
    </header>

    <div v-if="error" class="question-alert" role="alert">
      <span>Couldn’t load questions. {{ error }}</span>
      <button class="btn small" :disabled="loading" @click="load()">Retry</button>
    </div>

    <div v-if="!loaded && loading" class="agents-empty">
      <span class="spinner"></span>
      <b>Loading questions…</b>
    </div>

    <template v-else>
      <div v-if="total" class="questions-board">
        <section v-for="col in columns" :key="col.key" class="question-column">
          <header class="question-column-head">
            <span>{{ col.label }}</span>
            <small>{{ col.hint }}</small>
            <em>{{ setsFor(col.key).length }}</em>
          </header>
          <div class="question-column-body">
            <article v-for="s in setsFor(col.key)" :key="s.id" :id="`question-${s.id}`" class="question-card" :class="{ open: open === s.id }" :title="s.id">
              <div class="question-head" role="button" tabindex="0" :aria-expanded="open === s.id" @click="toggleSet(s)" @keydown.enter.self="toggleSet(s)" @keydown.space.self.prevent="toggleSet(s)">
                <span class="question-status" :class="s.status">{{ answeredLabel(s) }}</span>
                <span class="question-title"><b :title="s.title">{{ s.title }}</b><small><template v-if="s.category">{{ s.category }}</template><template v-if="s.task_id"> · task {{ s.task_id }}</template><template v-if="s.created_at"> · {{ when(s.created_at) }}</template></small></span>
                <button class="question-delete" @click.stop="removeSet(s)">{{ deleteArmed === s.id ? 'Confirm delete' : 'Delete' }}</button>
                <span class="question-chev"><ChevronRight/></span>
              </div>
              <div v-if="open === s.id" class="question-body">
                <div v-if="sourceSession(s) || s.task_id || s.agent_id" class="question-source">
                  <span v-if="sourceSession(s)">{{ modeLabel(sourceMode(s)) }} · {{ titleOf(sourceSession(s)) }}</span>
                  <span v-else-if="s.agent_id">Agent {{ s.agent_id }}</span>
                  <button v-if="sourceSession(s)" class="btn small ghost" @click="openConversation(s)">Open conversation</button>
                  <button v-if="s.task_id" class="btn small ghost" @click="openTask(s)">Open board task</button>
                </div>
                <div v-if="s.task_context" class="question-context"><span>Task context</span><pre>{{ s.task_context }}</pre></div>
                <div v-if="s.agent_context" class="question-context"><span>Agent context</span><pre>{{ s.agent_context }}</pre></div>

                <div v-if="s.status === 'answered'" class="question-resolved">
                  <div v-for="q in s.questions" :key="q.id" class="question-resolved-item">
                    <p>{{ q.text }}</p>
                    <b>{{ answerText(q) }}</b>
                  </div>
                  <small v-if="s.answered_at">Answered {{ dateLabel(s.answered_at) }}</small>
                </div>

                <form v-else @submit.prevent="submit(s)">
                  <div v-for="q in s.questions" :key="q.id" class="question-item">
                    <p>{{ q.text }} <em v-if="q.required">*</em></p>
                    <div v-if="q.options?.length" class="question-options">
                      <label v-for="opt in q.options" :key="opt.id">
                        <input :type="q.type === 'multiple' ? 'checkbox' : 'radio'" :name="q.id" :checked="(answers[q.id]?.selected || []).includes(opt.id)" @change="choose(q, opt, $event.target.checked)" />
                        <span><b>{{ opt.label }}</b><small v-if="opt.description">{{ opt.description }}</small></span>
                        <em v-if="opt.recommended">recommended</em>
                      </label>
                    </div>
                    <input v-if="q.allow_custom || q.type === 'text'" v-model="answers[q.id].custom_text" class="custom-answer" placeholder="Your answer…" />
                  </div>
                  <div class="question-submit">
                    <small v-if="missingRequired(s)">Answer required questions to submit.</small>
                    <button class="btn primary" type="submit" :disabled="missingRequired(s) || submitting === s.id">{{ submitting === s.id ? 'Submitting…' : 'Submit answers' }}</button>
                  </div>
                </form>
              </div>
            </article>
            <div v-if="!setsFor(col.key).length" class="question-column-empty">Nothing here</div>
          </div>
        </section>
      </div>

      <div v-else-if="!error" class="agents-empty">
        <CircleCheck/>
        <h3>No questions yet</h3>
        <p>When a background worker needs your input, its question lands here.</p>
      </div>
    </template>
  </section>
</template>
