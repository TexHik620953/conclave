<script setup>
import { computed, inject, nextTick, ref } from 'vue'
import { ArrowRight, Globe, SquareTerminal, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { formatCommand, parsePairs, splitCommand } from '../configForm'

const props = defineProps({ cfg: Object })
const { ask, canLeave, update, error, busy } = inject('settings')
const servers = computed(() => Object.values(props.cfg.mcp).sort((a, b) => a.name.localeCompare(b.name)))
const selected = ref(servers.value[0]?.name)
const adding = ref(false)
const nameInput = ref(null)
const current = computed(() => adding.value ? null : props.cfg.mcp[selected.value])
const pairs = values => Object.entries(values || {}).map(([k, v]) => `${k}=${v}`).join('\n')
function values(m) {
  return {
    name: m?.name || '', type: m?.type || 'stdio', enabled: m?.enabled !== false,
    command: formatCommand(m?.command || []), url: m?.url || '',
    headers: pairs(m?.headers), environment: pairs(m?.environment),
  }
}
const form = ref(values(current.value))
const local = computed(() => form.value.type === 'stdio')
const dirty = computed(() => JSON.stringify(form.value) !== JSON.stringify(values(current.value)))
const transports = [
  ['stdio', 'Local process', SquareTerminal, 'Start a command on the machine running Conclave.'],
  ['http', 'HTTP endpoint', Globe, 'Connect to a running MCP server by URL.'],
]
function reset(name = selected.value) {
  error('')
  selected.value = name
  adding.value = false
  form.value = values(current.value)
}
async function select(name) {
  if (name !== current.value?.name && await canLeave()) reset(name)
}
async function startAdd(type = 'stdio') {
  if (!await canLeave()) return
  error('')
  adding.value = true
  form.value = { ...values(), type }
  await nextTick()
  nameInput.value?.focus()
}
async function save() {
  const m = form.value
  const name = m.name.trim()
  if (!name) return error('Enter a server name.')
  if (adding.value && props.cfg.mcp[name]) return error('This server already exists. Select it to edit its settings.')
  const payload = { name, type: m.type, enabled: m.enabled }
  try {
    if (local.value) {
      payload.command = splitCommand(m.command)
      if (!payload.command[0]?.trim()) return error('Enter the command that starts the local server.')
      payload.environment = parsePairs(m.environment, 'Environment')
    } else {
      payload.url = m.url.trim()
      if (!/^https?:\/\/\S+$/i.test(payload.url)) return error('Enter an HTTP(S) URL for the MCP server.')
      payload.headers = parsePairs(m.headers, 'Headers')
    }
  } catch (e) { return error(e.message) }
  if (current.value && m.type !== current.value.type) {
    const removed = local.value ? 'URL and headers' : 'command and environment variables'
    if (!await ask(`Change transport for “${name}”?`, `Saving will remove the old ${removed}.`, 'Change transport')) return
  } else if (current.value && !local.value && current.value.url !== payload.url && m.headers.trim()) {
    if (!await ask('Send headers to the new address?', `Check that ${payload.url} is trusted before sharing the configured headers.`, 'Save address')) return
  }
  await update(() => api.saveMCP(payload), 'MCP server saved', () => reset(name))
}
async function remove() {
  const name = selected.value
  if (!await ask(`Remove “${name}”?`, 'All projects will lose access to its tools. You can disable the server to keep the connection settings.', 'Remove server')) return
  await update(() => api.deleteMCP(name), 'MCP server deleted', () => reset(servers.value[0]?.name || ''))
}
defineExpose({ dirty, addLabel: computed(() => !adding.value && servers.value.length ? 'Add server' : ''), startAdd })
</script>

<template>
  <div v-if="!servers.length && !adding" class="config-empty">
    <h3>Connect your first tool server</h3>
    <p>Choose how Conclave should reach it.</p>
    <div class="transport-choices">
      <button v-for="[type, label, icon, hint] of transports" :key="type" @click="startAdd(type)">
        <component :is="icon"/><b>{{ label }}</b><p>{{ hint }}</p><ArrowRight/>
      </button>
    </div>
  </div>
  <div v-else :class="{ 'config-grid': servers.length }">
    <aside v-if="servers.length" class="provider-side">
      <div class="settings-list-head">Servers <span class="count-pill">{{ servers.length }}</span></div>
      <button v-for="m in servers" :key="m.name" :aria-pressed="current?.name === m.name"
        :class="['provider-item', { active: current?.name === m.name }]" @click="select(m.name)">
        <span class="provider-name">{{ m.name }}</span>
        <small>{{ m.type === 'stdio' ? 'Local' : 'HTTP' }} · {{ m.enabled ? 'Enabled' : 'Disabled' }}</small>
      </button>
    </aside>
    <form class="editor-card" @submit.prevent="save">
      <div class="editor-head">
        <div><h3>{{ adding ? 'New MCP server' : selected }}</h3></div>
        <label class="check-setting"><input v-model="form.enabled" type="checkbox"/> Enabled</label>
      </div>
      <label v-if="adding" class="field"><span>Name</span><input ref="nameInput" v-model="form.name" placeholder="playwright" /></label>
      <div class="field">
        <span>Transport</span>
        <div class="segmented" role="group" aria-label="Transport">
          <button v-for="[type, label, icon] of transports" :key="type" type="button" :aria-pressed="form.type === type" @click="form.type = type; error('')">
            <component :is="icon"/>{{ label }}
          </button>
        </div>
      </div>
      <template v-if="local">
        <label class="field"><span>Command</span>
          <input v-model="form.command" placeholder="npx -y @playwright/mcp@latest" spellcheck="false"/>
          <small>Use quotes around paths or arguments with spaces. The process communicates over stdio.</small>
        </label>
        <label class="field"><span>Environment variables</span>
          <textarea v-model="form.environment" rows="3" placeholder="TOKEN=${MCP_TOKEN}" spellcheck="false"></textarea>
          <small>One KEY=VALUE per line. Use ${VARIABLE} to reference a secret on the host.</small>
        </label>
      </template>
      <template v-else>
        <label class="field"><span>Server URL</span><input v-model="form.url" placeholder="https://example.com/mcp" spellcheck="false"/></label>
        <label class="field"><span>HTTP headers</span>
          <textarea v-model="form.headers" rows="3" placeholder="Authorization=Bearer ${MCP_TOKEN}" spellcheck="false"></textarea>
          <small>One KEY=VALUE per line. Use ${VARIABLE} to reference a secret on the host.</small>
        </label>
      </template>
      <p class="config-note" :class="{ 'chain-external': form.enabled && dirty }">
        {{ !form.enabled ? 'Disabled servers keep their settings. Their tools are unavailable to agents.'
          : local ? 'Only use trusted commands. Conclave runs this process with your system access.'
          : 'Only connect to endpoints you trust with tool arguments and headers.' }}
      </p>
      <div class="editor-actions save-actions">
        <button class="btn primary" :disabled="busy || (!dirty && !adding)">Save MCP server</button>
        <button v-if="adding || dirty" type="button" class="btn ghost" @click="reset()">{{ adding ? 'Cancel' : 'Discard' }}</button>
        <button v-if="!adding" type="button" class="btn small ghost danger" :disabled="dirty" @click="remove"><Trash2/>Remove</button>
      </div>
    </form>
  </div>
</template>
