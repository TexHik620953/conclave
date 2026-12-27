<script setup>
import { AlertTriangle, RotateCcw } from '@lucide/vue'
import { modelErrorMessage } from '../store'

defineProps({
  lastError: { type: String, default: '' },
  interrupted: Boolean,
  stopped: Boolean,
  forkPrompt: Boolean,
  lastMessage: { type: Object, default: null },
  canRecoverTurn: Boolean,
})
const emit = defineEmits(['continue', 'retry', 'logs', 'dismiss'])
</script>

<template>
  <div v-if="lastError" class="error-panel" role="alert">
    <div class="panel-copy">
      <span class="panel-icon"><AlertTriangle/></span>
      <div>
        <b>Request failed</b>
        <p>{{ modelErrorMessage(lastError) }}</p>
        <details v-if="modelErrorMessage(lastError) !== lastError">
          <summary>Technical details</summary>
          <p>{{ lastError }}</p>
        </details>
      </div>
    </div>
    <div class="panel-actions">
      <button v-if="canRecoverTurn && lastMessage && lastMessage.role !== 'user'" class="btn" @click="emit('continue')">Continue</button>
      <button v-if="canRecoverTurn && lastMessage" class="btn" @click="emit('retry')">Retry</button>
      <button class="btn ghost" @click="emit('logs')">Logs</button>
      <button class="btn ghost" @click="emit('dismiss')">Dismiss</button>
    </div>
  </div>
  <div v-else-if="interrupted" class="error-panel recovery-panel" role="status">
    <div class="panel-copy">
      <span class="panel-icon"><RotateCcw/></span>
      <div v-if="forkPrompt"><b>Prompt ready</b><p>Generate a reply here or add more context below.</p></div>
      <div v-else>
        <b>{{ stopped ? 'Response stopped' : 'Last run was interrupted' }}</b>
        <p>{{ lastMessage?.role === 'user' ? 'Retry your prompt or write a new message.' : 'Continue from here or retry the last response.' }}</p>
      </div>
    </div>
    <div class="panel-actions">
      <button v-if="lastMessage?.role !== 'user'" class="btn" @click="emit('continue')">Continue</button>
      <button class="btn ghost" @click="emit('retry')">{{ forkPrompt ? 'Generate reply' : 'Retry last turn' }}</button>
    </div>
  </div>
</template>
