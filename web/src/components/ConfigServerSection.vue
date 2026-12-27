<script setup>
import { computed, inject, ref } from 'vue'
import { Monitor, ShieldCheck, TriangleAlert } from '@lucide/vue'
import { api } from '../api'

const props = defineProps({ cfg: Object })
const { ask, update, error } = inject('settings')
const origin = location.origin
const localAddress = '127.0.0.1:8787'
const saved = computed(() => props.cfg.server.address || localAddress)
const address = ref(saved.value)
const dirty = computed(() => address.value.trim() !== saved.value)
const match = computed(() => address.value.trim().match(/^(\[[\da-f:]+\]|[a-z\d.-]*):(\d+)$/i))
const valid = computed(() => match.value && Number(match.value[2]) > 0 && Number(match.value[2]) < 65536)
const isLocal = computed(() => /^(127\.0\.0\.1|localhost|\[::1\])$/i.test(match.value?.[1]))
function reset() {
  error('')
  address.value = saved.value
}
async function save() {
  if (!dirty.value) return
  if (!valid.value) return error('Enter a listen address as HOST:PORT with a port from 1 to 65535, for example 127.0.0.1:8787.')
  if (!isLocal.value && !await ask('Allow network access?', `Listening on ${address.value.trim()} could let others control your projects without signing in. Use this address only on a trusted network.`, 'Save address')) return
  await update(() => api.saveServer({ address: address.value.trim() }), 'Server address saved. Restart conclave serve to apply.', reset)
}
defineExpose({ dirty })
</script>

<template>
  <div class="config-grid server-grid">
    <aside class="server-status">
      <h3><Monitor/>This connection</h3>
      <code>{{ origin }}</code>
      <h3>Saved listen address</h3>
      <code>{{ saved }}</code>
    </aside>
    <form class="editor-card" @submit.prevent="save">
      <div class="editor-head"><div><h3>Listen address</h3><p>Restart <code>conclave serve</code> to apply changes. This connection stays open until then.</p></div></div>
      <label class="field"><span>Host and port</span>
        <input v-model="address" aria-label="Listen address" :placeholder="localAddress" spellcheck="false"/>
      </label>
      <div v-if="valid && isLocal" class="access-note"><ShieldCheck/>Only this computer can connect directly.</div>
      <div v-else-if="valid" role="alert" class="access-note warning"><TriangleAlert/>Other devices may be able to access files and run commands. Conclave has no authentication.</div>
      <p v-else class="config-note">Use HOST:PORT, for example {{ localAddress }}.</p>
      <button v-if="address !== localAddress" type="button" class="link-btn" @click="address = localAddress; error('')">Use local default · {{ localAddress }}</button>
      <div class="editor-actions save-actions">
        <button class="btn primary" :disabled="!dirty">Save server address</button>
        <button v-if="dirty" class="btn ghost" type="button" @click="reset">Discard</button>
      </div>
    </form>
  </div>
</template>
