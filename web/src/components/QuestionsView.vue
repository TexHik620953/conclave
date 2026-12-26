<script setup>
import { CircleCheck } from '@lucide/vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { openSession, store, toast } from '../store'
import { modeLabel, titleOf } from '../conversations'

const sets = ref([])
const loading = ref(false)
const open = computed(() => store.openQuestionId)
const answers = reactive({})
const deleteArmed = ref('')

const columns = [
  { key: 'needs_answer', label: 'Needs answer', hint: 'waiting for you' },
  { key: 'master_review', label: 'Coordinator review', hint: 'AI is reviewing' },
  { key: 'answered_me', label: 'Answered by me', hint: 'resolved' },
  { key: 'answered_ai', label: 'Answered by AI', hint: 'resolved automatically' },
]

let request = 0
onMounted(load)
onBeforeUnmount(() => { request++ })
watch(() => store.counters.questions, load)
watch(() => store.openQuestionId, focusRequested)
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
  for (const q of set.questions || []) answers[q.id] ??= { selected: [], custom_text: '' }
  nextTick(() => document.getElementById(`question-${id}`)?.scrollIntoView({ block: 'nearest', inline: 'nearest' }))
}

async function load() {
  const version = ++request
  loading.value = true
  try {
    const data = await api.questions(store.workspace.id)
    if (version !== request) return
    sets.value = data.questions || []
    loading.value = false
    focusRequested()
  } catch (e) {
    if (version === request) { loading.value = false; toast(e.message, 'error') }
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
function answeredByMe(set) {
  return set.status === 'answered' && !answeredByAI(set)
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
function toggleSet(id) {
  store.openQuestionId = open.value === id ? '' : id
}
function choose(q, opt, checked) {
  const a = answers[q.id] || (answers[q.id] = { selected: [], custom_text: '' })
  if (q.type === 'multiple') {
    a.selected = checked ? [...a.selected, opt.id] : a.selected.filter(x => x !== opt.id)
  } else {
    a.selected = [opt.id]
  }
}
async function removeSet(set) {
  if (deleteArmed.value !== set.id) {
    deleteArmed.value = set.id
    setTimeout(() => { deleteArmed.value = '' }, 4000)
    return
  }
  deleteArmed.value = ''
  try {
    await api.deleteQuestion(store.workspace.id, set.id)
    if (open.value === set.id) store.openQuestionId = ''
    await load()
    toast('question deleted')
  }
  catch (e) { toast(e.message, 'error') }
}
async function submit(set) {
  const payload = {}
  for (const q of set.questions) {
    const a = answers[q.id] || { selected: [], custom_text: '' }
    payload[q.id] = { id: q.id, selected: a.selected || [], custom_text: a.custom_text || '' }
  }
  try {
    await api.answerQuestions(store.workspace.id, set.id, payload)
    toast('answers submitted')
    store.openQuestionId = ''
    await load()
  } catch (e) { toast(e.message, 'error') }
}
function answerText(q) {
  const selected = (q.options || []).filter(opt => (q.selected || []).includes(opt.id)).map(opt => opt.label)
  if (q.custom_text) selected.push(q.custom_text)
  return selected.filter(Boolean).join(', ') || 'No answer'
}
function statusLabel(s) {
  return ({ pending_human: 'Needs human', pending_answer: 'Needs answer', pending_master: 'Coordinator review', answered: 'Resolved' })[s] || s
}
function dateLabel(value) {
  return value ? new Date(value).toLocaleString() : ''
}
const total = computed(() => sets.value.length)
</script>

<template>
  <section class="questions-shell">
    <header class="page-head">
      <div><h2>Questions</h2><p>Questions from background workers and tasks · {{ total }} total</p></div>
      <button class="btn small ghost" :disabled="loading" @click="load">Refresh</button>
    </header>

    <div v-if="!total && !loading" class="agents-empty">
      <CircleCheck/>
      <h3>No questions yet</h3>
      <p>When a background worker needs your input, its question lands here.</p>
    </div>
    <div v-else class="questions-board">
      <section v-for="col in columns" :key="col.key" class="question-column">
        <header class="question-column-head">
          <span>{{ col.label }}</span>
          <small>{{ col.hint }}</small>
          <em>{{ setsFor(col.key).length }}</em>
        </header>
        <div class="question-column-body">
          <article v-for="s in setsFor(col.key)" :key="s.id" :id="`question-${s.id}`" class="question-card" :class="{ open: open === s.id }">
            <div class="question-head" role="button" tabindex="0" :aria-expanded="open === s.id" @click="toggleSet(s.id)" @keydown.enter.self="toggleSet(s.id)" @keydown.space.self.prevent="toggleSet(s.id)">
              <span class="question-status" :class="s.status">{{ answeredLabel(s) }}</span>
              <span class="question-title"><b>{{ s.title }}</b><small>{{ s.id }} · {{ s.category }}<template v-if="s.task_id"> · task {{ s.task_id }}</template></small></span>
              <span class="question-chev">{{ open === s.id ? '▾' : '▸' }}</span>
              <button class="question-delete" @click.stop="removeSet(s)">{{ deleteArmed === s.id ? 'Confirm delete' : 'Delete' }}</button>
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
                <div class="question-submit"><button class="btn primary" type="submit">Submit answers</button></div>
              </form>
            </div>
          </article>
          <div v-if="!setsFor(col.key).length" class="question-column-empty">Nothing here</div>
        </div>
      </section>
    </div>
  </section>
</template>
