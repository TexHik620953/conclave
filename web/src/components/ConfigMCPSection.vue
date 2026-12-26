<script setup>
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { toast } from '../store'
import { parsePairs, splitCommand } from '../configForm'
import AppSelect from './AppSelect.vue'

const props = defineProps({
  cfg: { type: Object, default: null },
  reload: { type: Function, required: true },
})
const emit = defineEmits(['error'])

const mcpEditing = ref('')
const mcpDeleteArmed = ref('')
const savingMCP = ref(false)
const mcpForm = reactive({ name: '', type: 'stdio', url: '', command: '', headers: '', environment: '', enabled: true })
let mcpTimer = null

const mcpServers = computed(() => Object.values(props.cfg?.mcp || {}).sort((a, b) => a.name.localeCompare(b.name)))

function selectMCP(name) {
  const m = props.cfg?.mcp?.[name]
  if (!m) return
  clearTimeout(mcpTimer)
  mcpEditing.value = name
  mcpDeleteArmed.value = ''
  emit('error', '')
  Object.assign(mcpForm, {
    name, type: m.type === 'http' ? 'http' : 'stdio', url: m.url || '',
    command: (m.command || []).join(' '),
    headers: Object.entries(m.headers || {}).map(([k, v]) => `${k}=${v}`).join('\n'),
    environment: Object.entries(m.environment || {}).map(([k, v]) => `${k}=${v}`).join('\n'),
    enabled: m.enabled !== false,
  })
}
function newMCP() {
  clearTimeout(mcpTimer)
  mcpDeleteArmed.value = ''
  emit('error', '')
  mcpEditing.value = '__new__'
  Object.assign(mcpForm, { name: '', type: 'stdio', url: '', command: '', headers: '', environment: '', enabled: true })
}
async function saveMCP() {
  if (savingMCP.value) return
  emit('error', '')
  const name = mcpForm.name.trim()
  if (!name) {
    emit('error', 'MCP server name is required.')
    toast('MCP server name is required.', 'error')
    return
  }
  let command = []
  let headers
  let environment
  try {
    if (mcpForm.type === 'stdio') {
      command = splitCommand(mcpForm.command)
      if (!command.length) throw new Error('Command is required for a stdio MCP server.')
    } else if (!/^https?:\/\/\S+$/i.test(mcpForm.url.trim())) {
      throw new Error('Enter an HTTP(S) URL for the MCP server.')
    }
    headers = parsePairs(mcpForm.headers, 'Headers')
    environment = parsePairs(mcpForm.environment, 'Environment')
  } catch (e) {
    emit('error', e.message)
    toast(e.message, 'error')
    return
  }
  savingMCP.value = true
  try {
    await api.saveMCP({
      name, type: mcpForm.type, url: mcpForm.type === 'http' ? mcpForm.url.trim() : '', command,
      headers, environment, enabled: mcpForm.enabled,
    })
    await props.reload()
    await nextTick()
    selectMCP(name)
    toast('MCP server saved')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingMCP.value = false }
}
async function removeMCP() {
  if (!mcpEditing.value || mcpEditing.value === '__new__' || savingMCP.value) return
  if (mcpDeleteArmed.value !== mcpEditing.value) {
    mcpDeleteArmed.value = mcpEditing.value
    clearTimeout(mcpTimer)
    mcpTimer = setTimeout(() => { mcpDeleteArmed.value = '' }, 4000)
    return
  }
  const name = mcpEditing.value
  mcpDeleteArmed.value = ''
  clearTimeout(mcpTimer)
  savingMCP.value = true
  emit('error', '')
  try {
    await api.deleteMCP(name)
    mcpEditing.value = ''
    await props.reload()
    await nextTick()
    if (mcpServers.value.length) selectMCP(mcpServers.value[0].name)
    toast('MCP server deleted')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingMCP.value = false }
}
watch(mcpServers, list => {
  if (!mcpEditing.value && list.length) selectMCP(list[0].name)
  else if (mcpEditing.value && mcpEditing.value !== '__new__' && !props.cfg?.mcp?.[mcpEditing.value]) {
    if (list.length) selectMCP(list[0].name)
    else mcpEditing.value = ''
  }
}, { immediate: true })
onBeforeUnmount(() => clearTimeout(mcpTimer))
</script>

<template>
  <div class="config-grid">
    <aside class="provider-side">
      <button v-for="m in mcpServers" :key="m.name" :class="['provider-item', { active: mcpEditing === m.name }]" @click="selectMCP(m.name)">
        <span class="provider-name">{{ m.name }}</span>
        <small>{{ m.type }} · {{ m.enabled === false ? 'disabled' : 'enabled' }}</small>
      </button>
      <button class="provider-item add" @click="newMCP">+ Add MCP server</button>
    </aside>
    <div v-if="mcpEditing" class="config-editor">
      <div class="editor-card">
        <div class="editor-head">
          <div><h3>{{ mcpEditing === '__new__' ? 'New MCP server' : mcpForm.name }}</h3><p class="muted">stdio or HTTP MCP server</p></div>
          <button v-if="mcpEditing !== '__new__'" class="btn ghost danger" :disabled="savingMCP" @click="removeMCP">{{ mcpDeleteArmed === mcpEditing ? 'Confirm delete' : 'Delete' }}</button>
        </div>
        <div class="form-row">
          <label class="field"><span>Name</span><input v-model="mcpForm.name" :disabled="mcpEditing !== '__new__'" placeholder="playwright" /></label>
          <div class="field"><span>Transport</span><AppSelect v-model="mcpForm.type" :options="['stdio', 'http']" aria-label="Transport" /></div>
        </div>
        <label v-if="mcpForm.type === 'stdio'" class="field"><span>Command</span><input v-model="mcpForm.command" placeholder="npx -y @playwright/mcp@latest" /><small>Split on spaces; wrap arguments containing spaces in quotes.</small></label>
        <label v-else class="field"><span>Server URL</span><input v-model="mcpForm.url" placeholder="https://example.com/mcp" /></label>
        <div class="form-row">
          <label class="field"><span>Headers, KEY=VALUE per line</span><textarea v-model="mcpForm.headers" rows="3" placeholder="Authorization=Bearer ${MCP_TOKEN}"></textarea></label>
          <label class="field"><span>Environment, KEY=VALUE per line</span><textarea v-model="mcpForm.environment" rows="3" placeholder="TOKEN=${MCP_TOKEN}"></textarea></label>
        </div>
        <label class="field"><span><input v-model="mcpForm.enabled" type="checkbox" /> Enabled</span></label>
        <div class="editor-actions"><button class="btn primary" :disabled="savingMCP" @click="saveMCP">{{ savingMCP ? 'Saving…' : 'Save MCP server' }}</button></div>
      </div>
    </div>
    <div v-else class="config-empty"><h3>No server selected</h3><p>Choose an MCP server or add one to connect external tools.</p></div>
  </div>
</template>
