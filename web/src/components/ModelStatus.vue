<script setup>
import { ref, watch } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { api } from '../api'

const props = defineProps({ workspace: String, model: String })
const status = ref('')
const error = ref('')
let generation = 0

async function check() {
  const run = ++generation
  const [provider, ...parts] = props.model.split('/')
  const id = parts.join('/')
  status.value = 'Checking model…'
  error.value = ''
  try {
    const { models } = await api.providerModels(props.workspace, provider)
    if (run !== generation) return
    status.value = models?.some(m => m.id === id || (provider === 'ollama' && m.id === `${id}:latest`))
      ? 'Model available' : 'Model not listed'
  } catch (e) {
    if (run !== generation) return
    status.value = /connection refused|actively refused|ECONNREFUSED/i.test(e.message)
      ? `${provider === 'ollama' ? 'Ollama' : provider} offline` : 'Check failed'
    error.value = e.message
  }
}
watch(() => [props.workspace, props.model], () => {
  generation++
  status.value = ''
  error.value = ''
  if (props.workspace && props.model.startsWith('ollama/')) check()
}, { immediate: true })
</script>

<template>
  <button class="model-status" :class="{ available: status === 'Model available', warning: error || status === 'Model not listed' }"
    :title="error || `Check whether the provider lists ${model}`" :disabled="status.startsWith('Checking')" @click="check">
    <RefreshCw/><span aria-live="polite">{{ status || 'Check model' }}</span>
  </button>
</template>
