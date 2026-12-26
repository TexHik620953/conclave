<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api'
import { toast } from '../store'

const props = defineProps({
  cfg: { type: Object, default: null },
  reload: { type: Function, required: true },
})
const emit = defineEmits(['error'])

const serverAddress = ref('')
const savingServer = ref(false)
watch(() => props.cfg?.server?.address, address => { serverAddress.value = address || '' }, { immediate: true })
const serverDirty = computed(() => serverAddress.value.trim() !== (props.cfg?.server?.address || ''))

async function saveServerConfig() {
  if (savingServer.value) return
  const address = serverAddress.value.trim()
  const match = address.match(/^(\[[\dA-Fa-f:]+\]|[^\s:]*):(\d+)$/)
  const port = match ? Number(match[2]) : 0
  if (!match || !Number.isInteger(port) || port < 1 || port > 65535) {
    emit('error', 'Enter a listen address as HOST:PORT, for example 127.0.0.1:8787.')
    return
  }
  savingServer.value = true
  emit('error', '')
  try {
    await api.saveServer({ address })
    await props.reload()
    await nextTick()
    serverAddress.value = props.cfg?.server?.address || address
    toast('Server address saved. Restart conclave serve to apply.')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingServer.value = false }
}
</script>

<template>
  <div class="config-grid">
    <aside class="provider-side">
      <div class="provider-item static active">
        <span class="provider-name">Web server</span>
        <small>Saved: {{ cfg?.server?.address || '127.0.0.1:8787' }}</small>
      </div>
    </aside>
    <div class="config-editor">
      <div class="editor-card">
        <div class="editor-head"><div><h3>Web server</h3><p class="muted">Address used by <code>conclave serve</code></p></div></div>
        <label class="field full"><span>Listen address</span><input v-model="serverAddress" :disabled="savingServer" placeholder="127.0.0.1:8787" /></label>
        <div class="server-hint">
          Use <code>127.0.0.1:8787</code> for local access. Other interfaces can expose this unauthenticated server to your network.
        </div>
        <div class="server-warning">Restart <code>conclave serve</code> to apply the new address.</div>
        <div class="editor-actions"><button class="btn primary" :disabled="savingServer || !serverDirty" @click="saveServerConfig">{{ savingServer ? 'Saving…' : 'Save server address' }}</button></div>
      </div>
    </div>
  </div>
</template>
