<script setup>
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { modelErrorMessage, store, toast } from '../store'
import AppSelect from './AppSelect.vue'

const props = defineProps({
  cfg: { type: Object, default: null },
  reload: { type: Function, required: true },
})
const emit = defineEmits(['error'])
let keyTimer = null
let openaiPollTimer = null
let deleteTimer = null
const selected = ref('')
const providerForm = reactive({ name: '', base_url: '', max_parallel: 8 })
const keyInput = ref('')
const keyArmed = ref(false)
const remote = ref([])
const saving = ref(false)
const testResult = ref('')
let testVersion = 0
const testing = ref(false)
const addingProvider = ref(false)
const editingProvider = ref(false)
const openaiLoginPending = ref(false)
const openaiLoginError = ref('')
const openaiLoginUrl = ref('')
const deleteArmed = ref(false)
const deleteModelArmed = ref('')
const addingModel = ref('')
const manualModel = reactive({ id: '', context: 128000, max_output: 8192 })
const remoteSearch = ref('')

const providers = computed(() => {
  const p = props.cfg?.providers || {}
  return Object.values(p).sort((a, b) => a.name.localeCompare(b.name))
})
const current = computed(() => props.cfg?.providers?.[selected.value] || null)
const providerDirty = computed(() => !!current.value && (
  providerForm.base_url !== current.value.base_url || Number(providerForm.max_parallel) !== (current.value.max_parallel || 8) || !!keyInput.value
))
function resetTest() {
  testVersion++
  remote.value = []
  remoteSearch.value = ''
  testing.value = false
  testResult.value = ''
}
watch([() => providerForm.base_url, keyInput, () => providerForm.max_parallel], resetTest)
const models = ref([])
watch(current, provider => {
  models.value = Object.entries(provider?.models || {}).map(([id, m]) => ({ id, ...m })).sort((a, b) => a.id.localeCompare(b.id))
})
const availableRemote = computed(() => {
  const q = remoteSearch.value.toLowerCase().trim()
  return remote.value.filter(r => !current.value?.models?.[r.id] && (!q || (r.id || '').toLowerCase().includes(q))).slice(0, 400)
})

function selectProvider(name) {
  editingProvider.value = false
  selected.value = name
  deleteArmed.value = false
  deleteModelArmed.value = ''
  keyArmed.value = false
  emit('error', '')
  keyInput.value = ''
  resetTest()
  const p = props.cfg.providers[name]
  Object.assign(providerForm, { name, base_url: p.base_url, max_parallel: p.max_parallel || 8 })
  addingProvider.value = false
}
function startAdd() {
  editingProvider.value = true
  addingProvider.value = true
  selected.value = ''
  Object.assign(providerForm, { name: '', base_url: '', max_parallel: 4 })
  keyInput.value = ''
  keyArmed.value = false
  resetTest()
  emit('error', '')
}
function stopOpenAIPoll() {
  if (openaiPollTimer) clearTimeout(openaiPollTimer)
  openaiPollTimer = null
}
async function pollOpenAILogin() {
  try {
    const st = await api.openaiLoginStatus()
    if (st.authenticated) {
      openaiLoginPending.value = false
      openaiLoginError.value = ''
      stopOpenAIPoll()
      await props.reload(); await nextTick()
      toast(st.plan_usage ? 'Signed in with ChatGPT' : 'Signed in, but ChatGPT plan usage was not granted')
      return
    }
    if (st.error) {
      openaiLoginPending.value = false
      openaiLoginError.value = st.error
      stopOpenAIPoll()
      await props.reload(); await nextTick()
      return
    }
    if (st.pending) {
      openaiPollTimer = setTimeout(pollOpenAILogin, 1500)
    } else {
      openaiLoginPending.value = false
    }
  } catch (e) {
    openaiLoginPending.value = false
    openaiLoginError.value = e.message
  }
}
async function openaiLogin() {
  openaiLoginError.value = ''
  openaiLoginUrl.value = ''
  stopOpenAIPoll()
  try {
    const res = await api.openaiLogin()
    openaiLoginUrl.value = res.auth_url || ''
    openaiLoginPending.value = true
    openaiPollTimer = setTimeout(pollOpenAILogin, 1500)
  } catch (e) {
    openaiLoginPending.value = false
    openaiLoginError.value = e.message
    toast(e.message, 'error')
  }
}
async function openaiLogout() {
  stopOpenAIPoll()
  openaiLoginPending.value = false
  openaiLoginError.value = ''
  openaiLoginUrl.value = ''
  try {
    await api.openaiLogout()
    await props.reload(); await nextTick()
    toast('Signed out of ChatGPT')
  } catch (e) {
    openaiLoginError.value = e.message
    toast(e.message, 'error')
  }
}
function cancelEdit() {
  const name = selected.value || providers.value[0]?.name
  if (name) selectProvider(name)
  else addingProvider.value = false
}
function useOllama() {
  Object.assign(providerForm, { name: 'ollama', base_url: 'http://127.0.0.1:11434/v1', max_parallel: 1 })
  keyInput.value = ''
}
async function saveProvider() {
  const name = providerForm.name.toLowerCase().trim()
  const base_url = providerForm.base_url.trim()
  if (!name || /[\s/]/.test(name) || !/^https?:\/\/\S+$/i.test(base_url) || !Number.isInteger(providerForm.max_parallel) || providerForm.max_parallel < 1) {
    emit('error', 'Enter a provider name without spaces or slashes, an HTTP(S) URL and a positive request limit.')
    return
  }
  if (addingProvider.value && props.cfg.providers[name]) { emit('error', 'That provider already exists. Select it to edit its settings.'); return }
  saving.value = true
  emit('error', '')
  try {
    await api.saveProvider({ name, base_url, max_parallel: providerForm.max_parallel, api_key: keyInput.value.trim() })
    await props.reload(); await nextTick()
    selectProvider(name)
    toast('Provider saved')
  } catch (e) { emit('error', e.message); }
  finally { saving.value = false }
}
async function removeProvider() {
  if (!selected.value) return
  if (!deleteArmed.value) {
    deleteArmed.value = true
    clearTimeout(deleteTimer)
    deleteTimer = setTimeout(() => { deleteArmed.value = false }, 4000)
    return
  }
  deleteArmed.value = false
  emit('error', '')
  try {
    await api.deleteProvider(selected.value)
    selected.value = ''
    await props.reload(); await nextTick()
    if (providers.value.length) selectProvider(providers.value[0].name)
    toast('Provider deleted')
  } catch (e) {
    emit('error', e.message)
    toast(e.message, 'error')
  }
}
async function clearKey() {
  if (!selected.value) return
  if (!keyArmed.value) {
    keyArmed.value = true
      keyTimer = setTimeout(() => { keyArmed.value = false }, 4000)
    return
  }
  keyArmed.value = false
  try { await api.setKey(selected.value, ''); await props.reload(); await nextTick(); toast('API key removed') }
  catch (e) { emit('error', e.message); toast(e.message, 'error') }
}
async function testProvider() {
  if (!selected.value || providerDirty.value) return
  resetTest()
  const version = testVersion
  testing.value = true
  try {
    const data = await api.testProvider(selected.value)
    if (version !== testVersion) return
    remote.value = data.models || []
    const count = remote.value.length
    testResult.value = `Connected · ${count} ${count === 1 ? 'model' : 'models'} listed by ${selected.value}.`
  } catch (e) {
    if (version === testVersion) testResult.value = modelErrorMessage(e.message)
  } finally { if (version === testVersion) testing.value = false }
}
async function addModel(m) {
  if (addingModel.value) return false
  addingModel.value = m.id
  try {
    await api.saveModel({
      provider: selected.value, model: m.id,
      context: m.context || 128000, max_output: m.max_output || 8192,
      tools: true, reasoning: false, effort_cap: false,
    })
    await props.reload(); await nextTick()
    toast('Model added: ' + m.id)
    return true
  } catch (e) { emit('error', e.message); toast(e.message, 'error'); return false }
  finally { addingModel.value = '' }
}
async function addManual() {
  const id = manualModel.id.trim()
  const context = Number(manualModel.context)
  const maxOutput = Number(manualModel.max_output)
  if (!id || !Number.isInteger(context) || context < 1 || !Number.isInteger(maxOutput) || maxOutput < 1) {
    emit('error', 'Enter a model ID and positive whole-number token limits.')
    toast('Enter a model ID and positive whole-number token limits.', 'error')
    return
  }
  if (current.value?.models?.[id]) { emit('error', 'Model already configured'); toast('Model already configured', 'error'); return }
  if (await addModel({ id, context, max_output: maxOutput })) manualModel.id = ''
}
async function saveModel(m) {
  const context = Number(m.context)
  const maxOutput = Number(m.max_output)
  if (!Number.isInteger(context) || context < 1 || !Number.isInteger(maxOutput) || maxOutput < 1) {
    emit('error', 'Context and max output must be positive whole numbers.')
    toast('Enter a model ID and positive whole-number token limits.', 'error')
    return
  }
  try {
    await api.saveModel({ provider: selected.value, model: m.id, context, max_output: maxOutput, tools: m.tools, reasoning: m.reasoning, effort_cap: m.effort })
    await props.reload(); await nextTick(); toast('Model saved: ' + m.id)
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
}
async function removeModel(m) {
  if (deleteModelArmed.value !== m.id) {
    deleteModelArmed.value = m.id
    clearTimeout(deleteTimer)
    deleteTimer = setTimeout(() => { deleteModelArmed.value = '' }, 4000)
    return
  }
  deleteModelArmed.value = ''
  emit('error', '')
  try {
    await api.deleteModel(selected.value, m.id)
    await props.reload(); await nextTick()
    toast('model removed')
  } catch (e) {
    emit('error', e.message)
    toast(e.message, 'error')
  }
}


watch(() => props.cfg, config => {
  if (!config) return
  if (!selected.value) {
    const activeModel = store.state?.session?.mode === 'conclave' ? store.profile?.master?.model : store.state?.session?.model
    const activeProvider = activeModel?.split('/')[0]
    selected.value = config.providers?.[activeProvider] ? activeProvider : providers.value[0]?.name || ''
    if (selected.value) selectProvider(selected.value)
  }
}, { immediate: true })
onBeforeUnmount(() => {
  clearTimeout(deleteTimer)
  clearTimeout(keyTimer)
  stopOpenAIPoll()
})
defineExpose({ startAdd, adding: addingProvider })
</script>

<template>    <div class="config-grid">
      <aside class="provider-side">
        <button v-for="p in providers" :key="p.name" :disabled="saving" :aria-pressed="selected === p.name" :class="['provider-item', { active: selected === p.name }]" @click="selectProvider(p.name)">
          <span class="provider-name">{{ p.name }}</span>
          <small>{{ Object.keys(p.models || {}).length }} configured · {{ p.auth === 'chatgpt' ? (cfg.chatgpt?.authenticated ? 'ChatGPT signed in' : 'ChatGPT login') : (p.has_key ? 'Key saved' : 'No key') }}</small>
        </button>
      </aside>

      <div class="config-editor">
        <template v-if="addingProvider || current">
          <div class="editor-card">
            <div class="editor-head">
              <div><h3>{{ addingProvider ? 'Connect a provider' : current.name }}</h3><p class="muted">{{ editingProvider ? 'Connection settings apply to all workspaces.' : current.base_url }}</p></div>
              <button v-if="!editingProvider" class="btn small ghost" @click="editingProvider = true">Edit connection</button>
              <button v-else-if="!addingProvider" class="btn small ghost danger" @click="removeProvider">{{ deleteArmed ? 'Confirm removal' : 'Remove provider' }}</button>
              <button v-else-if="!cfg.providers.ollama" class="btn small" @click="useOllama">Use local Ollama</button>
            </div>
            <template v-if="editingProvider">
            <div class="form-row">
              <label class="field"><span>Provider name</span><input v-model="providerForm.name" :disabled="!addingProvider" placeholder="openrouter" /></label>
              <label class="field"><span>Concurrent requests</span><input v-model.number="providerForm.max_parallel" type="number" min="1" /></label>
            </div>
            <label class="field"><span>OpenAI-compatible base URL</span><input v-model="providerForm.base_url" type="url" placeholder="https://api.openai.com/v1" /></label>
            <label class="field"><span>API key</span>
              <input v-model="keyInput" autocomplete="new-password" type="password" :placeholder="current?.has_key ? 'Leave blank to keep the saved key' : 'Optional for local servers'"/>
              <small v-if="current?.has_key">Saved key: {{ current.masked_key }}</small>
              <small v-else>No API key saved. Keys are stored only in the global config.</small>
            </label>
            <div class="editor-actions">
              <button class="btn primary" :disabled="saving || (!addingProvider && !providerDirty)" @click="saveProvider">{{ saving ? 'Saving…' : addingProvider ? 'Create provider' : 'Save changes' }}</button>
              <button class="btn ghost" :disabled="saving" @click="cancelEdit">Cancel</button>
              <button v-if="current?.has_key" class="btn small ghost danger" :disabled="saving" @click="clearKey">{{ keyArmed ? 'Confirm removal' : 'Remove API key' }}</button>
            </div>
            </template>
            <div v-else class="editor-actions">
              <button class="btn" :disabled="testing" @click="testProvider">{{ testing ? 'Checking…' : 'Test connection & find models' }}</button>
              <span class="muted">Concurrent request limit: {{ current.max_parallel || 8 }}</span>
              <span class="muted">{{ current.auth === 'chatgpt' ? (cfg.chatgpt?.authenticated ? 'ChatGPT sign-in active' : 'ChatGPT sign-in required') : (current.has_key ? 'API key saved' : 'No API key saved') }}</span>
            </div>
            <div v-if="current.auth === 'chatgpt'" class="editor-card openai-auth-card">
              <div class="editor-head">
                <div>
                  <h3>ChatGPT login</h3>
                  <p class="muted">Use your ChatGPT plan with Sign in with ChatGPT instead of an API key.</p>
                </div>
              </div>
              <template v-if="cfg.chatgpt?.authenticated">
                <p class="config-note">
                  Signed in as <b>{{ cfg.chatgpt.email || cfg.chatgpt.subject || 'ChatGPT account' }}</b>.
                  <span v-if="!cfg.chatgpt.plan_usage"> ChatGPT plan usage permission is not granted; sign in again to approve it.</span>
                </p>
                <div class="editor-actions">
                  <button class="btn small ghost" :disabled="openaiLoginPending" @click="openaiLogin">{{ openaiLoginPending ? 'Waiting for browser…' : 'Sign in again' }}</button>
                  <button class="btn small ghost danger" @click="openaiLogout">Sign out</button>
                </div>
              </template>
              <template v-else>
                <p class="config-note">Eligible ChatGPT Plus/Pro accounts can use their plan for eligible OpenAI models. No API key is needed.</p>
                <div class="editor-actions">
                  <button class="btn primary" :disabled="openaiLoginPending" @click="openaiLogin">{{ openaiLoginPending ? 'Waiting for browser…' : 'Sign in with ChatGPT' }}</button>
                  <a v-if="openaiLoginUrl" :href="openaiLoginUrl" target="_blank" rel="noreferrer" class="btn small ghost">Open sign-in page</a>
                </div>
              </template>
              <p v-if="openaiLoginError" role="alert" class="config-note error-text">{{ openaiLoginError }}</p>
            </div>
            <div v-if="testResult" role="status" class="connection-result" :class="{ success: testResult.startsWith('Connected') }">
              {{ testResult }}
            </div>
          </div>

          <div v-if="!addingProvider" class="editor-card">
            <div class="editor-head"><div><h3>Configured models</h3><p class="muted">Choose a model in Chat or configure Team models in Profiles.</p></div><span class="count-pill">{{ models.length }}</span></div>
            <div class="model-table">
              <details v-for="m in models" :key="selected + '/' + m.id" class="model-entry">
                <summary>{{ m.id }}<small>{{ m.context?.toLocaleString() }} tokens</small></summary>
                <div class="model-row">
                <label class="model-number"><span>Context</span><input aria-label="Context" v-model.number="m.context" type="number" /></label>
                <label class="model-number"><span>Max output</span><input aria-label="Max output" v-model.number="m.max_output" type="number" /></label>
                <span class="caps"><label><input v-model="m.tools" type="checkbox" /> Tools</label><label><input v-model="m.reasoning" type="checkbox" /> Reasoning</label><label><input v-model="m.effort" type="checkbox" /> Effort</label></span>
                <span class="row-actions"><button class="btn small" @click="saveModel(m)">Save model</button><button class="btn small ghost danger" @click="removeModel(m)">{{ deleteModelArmed === m.id ? 'Confirm' : 'Remove' }}</button></span>
                </div>
              </details>
              <div v-if="!models.length" class="muted pad">No models yet. Test connection and add from the provider list.</div>
            </div>

            <div v-if="remote.some(m => !current.models?.[m.id])" class="remote-models">
              <div class="remote-head"><h4>Available from provider</h4><span class="muted">{{ availableRemote.length }} models</span></div>
              <div class="remote-search"><input v-model="remoteSearch" placeholder="Filter models by name…" /></div>
              <div class="remote-list">
                <button v-for="m in availableRemote" :key="m.id" class="remote-model" :disabled="!!addingModel" @click="addModel(m)">
                  <span class="remote-model-name">{{ m.id }}</span>
                  <span class="remote-model-meta">{{ Math.round((m.context || 128000)/1000) }}k context <b>{{ addingModel === m.id ? 'Adding…' : 'Add ＋' }}</b></span>
                </button>
              </div>
              <div v-if="!availableRemote.length" class="muted pad-sm">No matching models.</div>
            </div>
            <details class="manual-model">
              <summary>Add model manually</summary>
              <div class="form-row three">
                <label class="field"><span>Model ID</span><input v-model="manualModel.id" placeholder="model id" /></label>
                <label class="field"><span>Context</span><input v-model.number="manualModel.context" type="number" min="1" /></label>
                <label class="field"><span>Max output</span><input v-model.number="manualModel.max_output" type="number" min="1" /></label>
                <button class="btn" :disabled="!!addingModel" @click="addManual">Add</button>
              </div>
            </details>
          </div>
        </template>
        <div v-else class="config-empty">
          <span>◇</span><h3>Select a provider</h3><p>Add a provider to configure models and API keys.</p>
        </div>
      </div>
    </div>

</template>
