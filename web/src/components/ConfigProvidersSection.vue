<script setup>
import { computed, inject, nextTick, ref } from 'vue'
import { ArrowUpRight, ChevronDown, CircleCheck, KeyRound, Pencil, Plus, RefreshCw, Search, Trash2 } from '@lucide/vue'
import { api } from '../api'
import { modelAssignments } from '../configForm'
import { modelErrorMessage, store } from '../store'
import ConfigChatGPT from './ConfigChatGPT.vue'

const props = defineProps({ cfg: Object })
const { ask, canLeave, update, error, busy, openAssignment } = inject('settings')
const providers = computed(() => Object.values(props.cfg.providers).sort((a, b) => a.name.localeCompare(b.name)))
const activeModel = (store.state?.session?.mode === 'conclave' && store.profile?.master?.model) || store.profile?.agent?.model
const initial = (activeModel || props.cfg.profiles[props.cfg.default_profile]?.agent.model)?.split('/')[0]
const selected = ref(props.cfg.providers[initial] ? initial : providers.value[0]?.name || '')
const adding = ref(false)
const current = computed(() => adding.value ? null : props.cfg.providers[selected.value])
const connection = ref(null)
const model = ref(null)
const original = ref(null)
const manual = ref(false)
const chatGPT = computed(() => (adding.value ? connection.value?.auth : current.value?.auth) === 'chatgpt')
const testing = ref(false)
const result = ref('')
const remote = ref([])
const query = ref('')
const filter = ref('')
const providerName = ref(null)
const assignments = computed(() => modelAssignments(props.cfg))
const uses = id => assignments.value.get(`${selected.value}/${id}`) || []
const models = computed(() => Object.entries(current.value?.models || {}).map(([id, m]) => ({ id, ...m })).sort((a, b) => a.id.localeCompare(b.id)))
const listed = computed(() => models.value.filter(m => matches(m.id, filter.value)))
const available = computed(() => remote.value.filter(m => !current.value?.models?.[m.id]))
const matches = (id, text) => id.toLowerCase().includes(text.toLowerCase().trim())
const found = computed(() => available.value.filter(m => matches(m.id, query.value)))
const inUse = computed(() => models.value.some(m => uses(m.id).length))
const lastLocalModel = computed(() => selected.value === 'ollama' && models.value.length === 1)
const dirty = computed(() => {
  const c = connection.value
  if (c) return !!(c.api_key || c.auth || c.name !== (current.value?.name || '') || c.base_url !== (current.value?.base_url || '') ||
    c.max_parallel !== (current.value?.max_parallel || (adding.value ? 4 : '')))
  return !!model.value && JSON.stringify(model.value) !== JSON.stringify(original.value)
})
const changingURL = computed(() => current.value?.key_configured &&
  current.value.base_url.replace(/\/+$/, '') !== connection.value?.base_url.trim().replace(/\/+$/, ''))
const authLabel = p => p.auth === 'chatgpt'
  ? (props.cfg.chatgpt?.authenticated ? 'ChatGPT signed in' : 'Sign in required')
  : p.has_key ? 'Key saved' : p.key_configured ? 'Key unavailable' : 'No key'

let version = 0
function resetDiscovery() {
  version++
  remote.value = []
  testing.value = false
  result.value = query.value = ''
}
function cancel() {
  error('')
  connection.value = model.value = original.value = null
  adding.value = manual.value = false
}
async function select(name) {
  if (current.value?.name === name || !await canLeave()) return
  cancel()
  resetDiscovery()
  filter.value = ''
  selected.value = name
}
async function editConnection(create = false) {
  if (!await canLeave()) return
  cancel()
  resetDiscovery()
  adding.value = create
  const p = current.value
  connection.value = { name: p?.name || '', base_url: p?.base_url || '', auth: '', api_key: '', max_parallel: p?.max_parallel || (create ? 4 : '') }
  await nextTick()
  if (create) providerName.value?.focus()
}
function save(action, message, done) {
  return update(action, message, () => {
    cancel()
    done?.()
  })
}
function saveConnection() {
  const c = connection.value
  const name = c.name.trim().toLowerCase()
  const base_url = c.auth === 'chatgpt' ? 'https://api.openai.com/v1' : c.base_url.trim()
  if (!name || /[\s/]/.test(name)) return error('Enter a provider name without spaces or slashes.')
  if (!/^https?:\/\/\S+$/i.test(base_url)) return error('Enter an HTTP(S) base URL.')
  if (c.max_parallel !== '' && (!Number.isInteger(c.max_parallel) || c.max_parallel < 1)) return error('Enter a positive whole number for concurrent requests or leave it blank.')
  if (changingURL.value && !c.api_key.trim()) return error('Enter a new API key for this address or remove the saved key first.')
  if (adding.value && props.cfg.providers[name]) { error('This provider already exists. Select it to edit its settings.'); return }
  return save(() => api.saveProvider({ name, base_url, auth: c.auth, max_parallel: Number(c.max_parallel), api_key: chatGPT.value ? '' : c.api_key.trim() }),
    'Provider saved', () => { selected.value = name; filter.value = '' })
}
async function removeProvider() {
  const name = selected.value
  if (!await ask(`Remove ${name}?`, 'This deletes the shared connection and all its configured models. Check any projects that are currently closed.', 'Remove provider')) return
  await save(() => api.deleteProvider(name), 'Provider deleted', () => { selected.value = providers.value[0]?.name || ''; filter.value = '' })
}
async function clearKey() {
  const name = selected.value
  if (await ask(`Remove the API key for ${name}?`, 'All projects using this connection will lose the saved key.', 'Remove key')) {
    await save(() => api.setKey(name, ''), 'API key removed')
  }
}
async function discover() {
  resetDiscovery()
  const request = version
  testing.value = true
  try {
    const data = await api.testProvider(selected.value)
    if (request !== version) return
    remote.value = data.models || []
    const count = remote.value.length
    result.value = `Connected · ${count} ${count === 1 ? 'model' : 'models'} listed by ${selected.value}.`
  } catch (e) {
    if (request === version) result.value = modelErrorMessage(e.message)
  } finally { if (request === version) testing.value = false }
}
async function editModel(m) {
  if (!await canLeave()) return
  const close = !manual.value && m && original.value?.id === m.id
  cancel()
  if (close) return
  manual.value = !m
  original.value = m || { id: '', context: 128000, max_output: 8192, tools: true, reasoning: false, effort: false }
  model.value = { ...original.value }
  if (!m) {
    await nextTick()
    document.getElementById('manual-model-id')?.focus()
  }
}
function saveModel(m, create = false) {
  const id = m.id.trim()
  const { context, max_output } = m
  if (!id || !Number.isInteger(context) || context < 1 || !Number.isInteger(max_output) || max_output < 1) {
    error('Enter a model ID and positive whole-number token limits.')
    return
  }
  if (create && current.value.models[id]) { error('Model already configured.'); return }
  return save(() => api.saveModel({
    provider: selected.value, model: id, context, max_output, tools: m.tools, reasoning: m.reasoning, effort_cap: m.effort,
  }), (create ? 'Model added: ' : 'Model saved: ') + id, () => { if (create) filter.value = '' })
}
async function addRemote(m) {
  if (!await canLeave()) return
  const context = m.context || 128000
  return saveModel({ id: m.id, context, max_output: m.max_output || Math.min(8192, context), tools: true, reasoning: false, effort: false }, true)
}
async function removeModel(id) {
  if (await ask(`Remove ${id}?`, `This removes the model from ${selected.value} for all projects. The provider connection stays available.`, 'Remove model')) {
    await save(() => api.deleteModel(selected.value, id), 'Model removed')
  }
}
defineExpose({ dirty, addLabel: computed(() => adding.value ? '' : 'Add provider'), startAdd: () => editConnection(true) })
</script>

<template>
  <div class="config-grid">
    <aside class="provider-side">
      <div class="settings-list-head">Providers <span class="count-pill">{{ providers.length }}</span></div>
      <button v-for="p in providers" :key="p.name" :aria-pressed="current?.name === p.name"
        :class="['provider-item', { active: current?.name === p.name }]" @click="select(p.name)">
        <span class="provider-name">{{ p.name }}<span class="count-pill" title="Configured models">{{ Object.keys(p.models || {}).length }}</span></span>
        <small>{{ authLabel(p) }}</small>
      </button>
    </aside>
    <div v-if="connection || current" class="config-editor">
      <section v-if="connection" class="editor-card">
        <div class="editor-head">
          <div><h3>{{ adding ? 'Connect a provider' : `Edit ${selected}` }}</h3><p>Connection settings apply to all projects.</p></div>
          <button v-if="current && selected !== 'ollama'" class="btn small ghost danger" :disabled="inUse || dirty" @click="removeProvider">Remove provider</button>
        </div>
        <div v-if="adding" class="segmented" role="group" aria-label="Connection type">
          <button :aria-pressed="!chatGPT" @click="connection.auth = ''">OpenAI-compatible</button>
          <button :aria-pressed="chatGPT" @click="connection.auth = 'chatgpt'">ChatGPT plan</button>
        </div>
        <div class="form-row">
          <label class="field"><span>Provider name</span><input ref="providerName" v-model="connection.name" :disabled="!adding" :placeholder="chatGPT ? 'openai' : 'my-provider'" /></label>
          <label class="field"><span>Concurrent requests</span><input v-model.number="connection.max_parallel" type="number" min="1" :placeholder="connection.name === 'ollama' ? '1' : 'From profile'" /></label>
        </div>
        <template v-if="!chatGPT">
          <label class="field"><span>OpenAI-compatible base URL</span><input v-model="connection.base_url" type="url" :disabled="current?.has_headers" placeholder="https://api.openai.com/v1" />
            <small v-if="current?.has_headers">This connection uses custom headers. Create a separate provider for another address.</small>
          </label>
          <label class="field"><span>API key</span>
            <input v-model="connection.api_key" autocomplete="new-password" type="password" :placeholder="changingURL ? 'New key for the new URL' : current?.has_key ? 'Leave blank to keep the saved key' : 'Optional for local servers'"/>
            <small v-if="current?.has_key">Saved key: {{ current.masked_key }}</small>
            <small v-else-if="current?.key_configured" class="chain-external">The configured environment variable is empty. Set it before connecting or enter a replacement key.</small>
            <small v-else>Keys are stored only in the global configuration.</small>
          </label>
          <p v-if="changingURL" class="chain-external">Enter a new key for this address, or cancel and remove the saved key first.</p>
        </template>
        <p v-else class="config-note">Uses ChatGPT sign-in at https://api.openai.com/v1. {{ adding ? 'After creating the connection, sign in and add models.' : 'The address is fixed.' }}</p>
        <p v-if="inUse && selected !== 'ollama'" class="config-note">Reassign the models used in Profiles before removing this provider.</p>
        <div class="editor-actions">
          <button class="btn primary" :disabled="busy || !dirty" @click="saveConnection">{{ adding ? 'Create provider' : 'Save changes' }}</button>
          <button class="btn ghost" @click="cancel">Cancel</button>
          <button v-if="current?.key_configured && !chatGPT" class="btn small ghost danger" :disabled="dirty" @click="clearKey">Remove API key</button>
        </div>
      </section>
      <template v-else>
        <section class="editor-card">
          <div class="editor-head">
            <div><h3>{{ current.name }}</h3><p class="endpoint">{{ current.base_url }}</p></div>
            <button class="btn small ghost" @click="editConnection()"><Pencil/>Edit connection</button>
          </div>
          <div class="connection-meta">
            <span><KeyRound/>{{ authLabel(current) }}</span>
            <span>Concurrency limit: {{ current.max_parallel || 'From profile' }}</span>
          </div>
          <ConfigChatGPT v-if="chatGPT" :status="cfg.chatgpt" />
          <div class="editor-actions">
            <button class="btn" :disabled="testing || (chatGPT && !cfg.chatgpt.authenticated)" @click="discover"><RefreshCw/>{{ testing ? 'Checking…' : 'Test connection & find models' }}</button>
            <span v-if="result" role="status" class="connection-result" :class="{ success: result.startsWith('Connected') }">{{ result }}</span>
          </div>
          <div v-if="available.length" class="remote-models">
            <div class="remote-head"><h4>Available from provider</h4><span class="muted">{{ found.length }} matches</span></div>
            <div class="remote-search"><input type="search" v-model="query" aria-label="Filter available models" placeholder="Filter models by name…"/></div>
            <div class="remote-list">
              <button v-for="m in found.slice(0, 400)" :key="m.id" class="remote-model" :disabled="busy" @click="addRemote(m)">
                <span class="remote-model-name">{{ m.id }}</span>
                <span class="remote-model-meta">{{ m.context ? `${m.context.toLocaleString()} context` : 'Default limits' }} <b>+ Add</b></span>
              </button>
            </div>
            <p v-if="found.length > 400" class="config-note">First 400 shown. Filter to narrow the results.</p>
            <p v-if="!found.length" class="config-note">No matching models.</p>
          </div>
        </section>
        <section class="editor-card">
          <div class="editor-head">
            <div><h3>Configured models <span class="count-pill">{{ models.length }}</span></h3><p>Context and maximum output are measured in tokens.</p></div>
            <button class="btn small" :disabled="manual" @click="editModel()"><Plus/>Add manually</button>
          </div>
          <label v-if="models.length > 5" class="field model-filter"><Search/><input type="search" v-model="filter" :disabled="dirty" aria-label="Filter configured models" placeholder="Find a model" @input="cancel"/></label>
          <div class="model-table">
            <div v-for="m in manual ? [original, ...listed] : listed" :key="`${selected}/${m.id}`" class="model-entry">
              <button v-if="m.id" class="model-summary" :aria-expanded="original?.id === m.id" @click="editModel(m)">
                <span><b>{{ m.id }}</b><small>{{ m.context.toLocaleString() }} context · {{ m.max_output.toLocaleString() }} output</small></span>
                <span class="cap-list">
                  <span v-for="cap in ['tools','reasoning','effort'].filter(c => m[c])" :key="cap" class="mini-badge">{{ cap }}</span>
                  <span v-if="uses(m.id).length" class="mini-badge accent"><CircleCheck/>In use</span>
                </span>
                <ChevronDown/>
              </button>
              <div v-if="original?.id === m.id" class="model-row">
                <label v-if="manual" class="field full"><span>Model ID</span><input id="manual-model-id" v-model="model.id" placeholder="model-id"/></label>
                <label class="field"><span>Context</span><input v-model.number="model.context" type="number" min="1"/></label>
                <label class="field"><span>Max output</span><input v-model.number="model.max_output" type="number" min="1"/></label>
                <span class="caps"><label><input v-model="model.tools" type="checkbox"/> Tools</label><label><input v-model="model.reasoning" type="checkbox"/> Reasoning</label><label><input v-model="model.effort" type="checkbox"/> Effort</label></span>
                <div v-if="uses(m.id).length" class="model-uses">
                  <p class="config-note">Used in these profiles. Select a role to reassign it before removal.</p>
                  <button v-for="(use, i) of uses(m.id)" :key="i" @click="openAssignment(use)">
                    {{ use.name }}{{ use.project ? ' (project)' : '' }} · {{ use.role }} <ArrowUpRight/>
                  </button>
                </div>
                <p v-if="lastLocalModel" class="config-note">Add another Ollama model before removing the last one.</p>
                <div class="editor-actions">
                  <button class="btn small primary" :disabled="!dirty || busy" @click="saveModel(model, manual)">{{ manual ? 'Add model' : 'Save model' }}</button>
                  <button class="btn small ghost" @click="cancel">Cancel</button>
                  <button v-if="!manual" class="btn small ghost danger" :disabled="!!uses(m.id).length || lastLocalModel || dirty" @click="removeModel(m.id)"><Trash2/>Remove</button>
                </div>
              </div>
            </div>
            <p v-if="!listed.length && !manual" class="config-note">{{ filter ? 'No matching models.' : 'Find models from the provider or enter a model ID manually.' }}</p>
          </div>
        </section>
      </template>
    </div>
    <div v-else class="config-empty"><h3>No provider selected</h3><p>Add a provider to configure connections and models.</p></div>
  </div>
</template>
