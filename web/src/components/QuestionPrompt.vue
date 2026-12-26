<script setup>
import { computed, reactive, ref, watch } from 'vue'
import { ArrowUp, CircleHelp } from '@lucide/vue'
import { answerQuestion } from '../store'

const props = defineProps({ set: { type: Object, required: true } })
const answers = reactive({})
const submitting = ref(false)
const heading = computed(() => {
  const title = (props.set.title || '').trim()
  const first = (props.set.questions?.[0]?.text || '').trim()
  return title || first || 'Clarification needed'
})
function showQuestionText(q, index) {
  return !(index === 0 && heading.value === (q.text || '').trim())
}

function reset() {
  for (const key of Object.keys(answers)) delete answers[key]
  for (const q of props.set?.questions || []) answers[q.id] = { selected: [], custom_text: '' }
  submitting.value = false
}
watch(() => props.set?.id, reset, { immediate: true })

function choose(q, opt, checked) {
  const a = answers[q.id] || (answers[q.id] = { selected: [], custom_text: '' })
  if (q.type === 'multiple') {
    a.selected = checked ? [...new Set([...a.selected, opt.id])] : a.selected.filter(id => id !== opt.id)
  } else {
    a.selected = checked ? [opt.id] : []
  }
}

async function submit() {
  if (submitting.value) return
  const payload = {}
  for (const q of props.set.questions || []) {
    const a = answers[q.id] || { selected: [], custom_text: '' }
    payload[q.id] = { id: q.id, selected: a.selected || [], custom_text: a.custom_text || '' }
  }
  submitting.value = true
  const ok = await answerQuestion(props.set.id, payload)
  if (!ok) submitting.value = false
}
</script>

<template>
  <section class="chat-question" aria-label="Agent question">
    <header class="chat-question-head">
      <span class="chat-question-icon"><CircleHelp/></span>
      <div class="chat-question-copy">
        <span class="chat-question-kicker">Agent asks</span>
        <h3>{{ heading }}</h3>
      </div>
    </header>
    <form class="chat-question-form" @submit.prevent="submit">
      <div v-for="(q, index) in set.questions" :key="q.id" class="question-item">
        <p v-if="showQuestionText(q, index)">{{ q.text }} <em v-if="q.required">*</em></p>
        <div v-if="q.options?.length" class="question-options">
          <label v-for="opt in q.options" :key="opt.id">
            <input :type="q.type === 'multiple' ? 'checkbox' : 'radio'" :name="`${set.id}:${q.id}`" :checked="(answers[q.id]?.selected || []).includes(opt.id)" @change="choose(q, opt, $event.target.checked)" />
            <span><b>{{ opt.label }}</b><small v-if="opt.description">{{ opt.description }}</small></span>
            <em v-if="opt.recommended">recommended</em>
          </label>
        </div>
        <input v-if="q.type === 'text' || q.allow_custom" v-model="answers[q.id].custom_text" class="custom-answer" :placeholder="q.type === 'text' && !q.options?.length ? 'Your answer…' : 'Other answer…'" />
      </div>
      <footer class="chat-question-actions">
        <small>Your answer goes back to this conversation.</small>
        <button class="btn primary" type="submit" :disabled="submitting">
          <ArrowUp v-if="!submitting"/><span>{{ submitting ? 'Sending…' : 'Send answer' }}</span>
        </button>
      </footer>
    </form>
  </section>
</template>
