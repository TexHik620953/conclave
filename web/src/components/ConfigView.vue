<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Cable, Cpu, Globe, Plus, Server, Users } from '@lucide/vue'
import { api } from '../api'
import { store, toast, refreshState, modelErrorMessage, switchProfile } from '../store'
import AppSelect from './AppSelect.vue'

const cfg = ref(null)
async function selectWorkspaceProfile(next) {
  const previous = store.profileName
  if (!next || next === previous) return
  if (profileDirty.value && profileName.value !== next && !confirm(`Discard unsaved changes to profile “${profileName.value}”?`)) return
  profileSwitching.value = true
  try {
    if (await switchProfile(next)) loadProfile(next, true)
  } finally { profileSwitching.value = false }
}
const tab = computed({ get: () => store.configTab, set: value => { store.configTab = value } })
const sections = [
  ['profiles', 'Profiles', Users, 'Assign models to Chat, the Team coordinator and workers.'],
  ['providers', 'Models', Cpu, 'Connect a provider, test the connection and choose which models to use.'],
  ['mcp', 'MCP servers', Cable, 'Connect external tools using a local process or HTTP.'],
  ['search', 'Web search', Globe, 'Choose how agents search the web.'],
  ['server', 'Server', Server, 'Choose where the Conclave web interface listens.'],
]
const section = computed(() => sections.find(([id]) => id === tab.value))
const profileName = ref('')
const defaultProfile = ref('')
const workspaceOverrides = ref([])
const permissionNames = {
  shell: 'Shell', write: 'File writes', outside_cwd: 'Outside workspace',
  network: 'Network', allow_private_network: 'Private network', yolo: 'YOLO flag',
}
const permissionConflicts = computed(() => cfg.value?.permissions?.filter(p => p.requested).length || 0)
const profileForm = ref(null)
const profileBaseline = ref('')
const profileScope = ref('global')
const newProfileName = ref('')
const profileSwitching = ref(false)
const savingDefault = ref(false)
const savingProfile = ref(false)
const creatingProfile = ref(false)
const workerRoleOptions = ['coder', 'senior', 'verifier', 'reviewer', 'tester', 'integrator', 'researcher', 'docs']
const effortOptions = ['low', 'medium', 'high', 'ultra']
const complexityOptions = [1, 2, 3, 4, 5]
const workerIDs = computed(() => {
  const set = new Set(workerRoleOptions)
  for (const w of (profileForm.value?.workers || [])) if (w.id) set.add(w.id)
  return [...set]
})
const selected = ref('')
const providerForm = reactive({ name: '', base_url: '', max_parallel: 8 })
const keyInput = ref('')
const keyArmed = ref(false)
const remote = ref([])
const loading = ref(true)
const saving = ref(false)
const testResult = ref('')
let testVersion = 0
const testing = ref(false)
const addingProvider = ref(false)
const editingProvider = ref(false)
const openaiLoginPending = ref(false)
const openaiLoginError = ref('')
const openaiLoginUrl = ref('')
let openaiPollTimer = null
const deleteArmed = ref(false)
const deleteModelArmed = ref('')
const addingModel = ref('')
const configError = ref('')
let deleteTimer = null
let keyTimer = null
let mcpTimer = null
let profileTimer = null
const manualModel = reactive({ id: '', context: 128000, max_output: 8192 })
const remoteSearch = ref('')
const mcpEditing = ref('')
const mcpDeleteArmed = ref('')
const savingMCP = ref(false)
const mcpForm = reactive({ name: '', type: 'stdio', url: '', command: '', headers: '', environment: '', enabled: true })
const searchForm = reactive({ provider: 'tavily', api_key: '', base_url: '', max_results: 5 })
const searchProviders = [
  { id: 'tavily', label: 'Tavily', hint: 'API key', description: 'Search API built for agents with focused, answer-ready results.' },
  { id: 'brave', label: 'Brave', hint: 'API key', description: 'Independent web index from Brave Search.' },
  { id: 'searxng', label: 'SearXNG', hint: 'Self-hosted', description: 'Meta-search through your own SearXNG instance. No API key needed.' },
  { id: 'exa', label: 'Exa', hint: 'API key', description: 'Neural search API for web research.' },
]
const activeSearchProvider = computed(() => searchProviders.find(p => p.id === searchForm.provider) || searchProviders[0])
const searchKeyArmed = ref(false)
const savingSearch = ref(false)
const serverAddress = ref('')
const savingServer = ref(false)

const mcpServers = computed(() => Object.values(cfg.value?.mcp || {}).sort((a, b) => a.name.localeCompare(b.name)))
const providers = computed(() => {
  const p = cfg.value?.providers || {}
  return Object.values(p).sort((a, b) => a.name.localeCompare(b.name))
})
const current = computed(() => cfg.value?.providers?.[selected.value] || null)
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
watch(tab, () => {
  configError.value = ''
  deleteArmed.value = false
  deleteModelArmed.value = ''
  keyArmed.value = false
  searchKeyArmed.value = false
})
onBeforeUnmount(() => {
  clearTimeout(deleteTimer)
  clearTimeout(keyTimer)
  clearTimeout(mcpTimer)
  clearTimeout(profileTimer)
})
const profileNames = computed(() => Object.keys(cfg.value?.profiles || {}).sort())
const globalProfileNames = computed(() => (cfg.value?.global_profiles?.length ? [...cfg.value.global_profiles] : profileNames.value).sort())
function isWorkspaceOverride(name) { return workspaceOverrides.value.includes(name) }
const allModels = computed(() => {
  const out = []
  for (const p of Object.values(cfg.value?.providers || {})) {
    for (const id of Object.keys(p.models || {})) out.push(p.name + '/' + id)
  }
  return out.sort()
})
const coordinatorModelOptions = computed(() => [{ value: '', label: 'Same as chat model' }, ...allModels.value])
const retryModelOptions = computed(() => [{ value: '', label: 'Same as model' }, ...allModels.value.map(m => ({ value: m, label: m }))])
const retryEffortOptions = computed(() => [{ value: '', label: 'Same effort' }, ...effortOptions.map(e => ({ value: e, label: e }))])
const models = ref([])
watch(current, provider => {
  models.value = Object.entries(provider?.models || {}).map(([id, m]) => ({ id, ...m })).sort((a, b) => a.id.localeCompare(b.id))
})
const availableRemote = computed(() => {
  const q = remoteSearch.value.toLowerCase().trim()
  return remote.value.filter(r => !current.value?.models?.[r.id] && (!q || (r.id || '').toLowerCase().includes(q))).slice(0, 400)
})
const searchDirty = computed(() => {
  const saved = cfg.value?.search || {}
  return searchForm.provider !== (saved.provider || 'tavily') ||
    Number(searchForm.max_results) !== (saved.max_results || 5) ||
    (searchForm.provider === 'searxng' && searchForm.base_url.trim() !== (saved.base_url || '')) ||
    !!searchForm.api_key.trim()
})
const serverDirty = computed(() => serverAddress.value.trim() !== (cfg.value?.server?.address || ''))

function syncSearchConfig(config) {
  const search = config?.search || {}
  Object.assign(searchForm, {
    provider: search.provider || 'tavily',
    max_results: search.max_results || 5,
    base_url: search.base_url || '',
    api_key: '',
  })
}

function optionalInt(value) {
  if (value === '' || value === null || value === undefined) return undefined
  const n = Number(value)
  return Number.isFinite(n) ? Math.trunc(n) : value
}

function profilePayload(form) {
  const profile = JSON.parse(JSON.stringify(form))
  profile.agent ||= { model: '', effort: 'medium' }
  profile.master ||= { model: '', effort: 'high' }
  profile.timeouts ||= {}
  profile.limits ||= { max_parallel: 8, max_iterations: 6 }
  profile.limits.max_parallel = Number(profile.limits.max_parallel)
  profile.limits.max_iterations = Number(profile.limits.max_iterations)
  for (const agent of [profile.agent, profile.master]) {
    const steps = optionalInt(agent.max_steps)
    if (steps === undefined) delete agent.max_steps
    else agent.max_steps = steps
  }
  for (const field of ['first_token', 'idle']) {
    profile.timeouts[field] = String(profile.timeouts[field] || '').trim()
  }
  profile.workers = (profile.workers || []).map(w => {
    const min = Number(w._min || 1)
    const max = Number(w._max || 5)
    const complexity = []
    for (let i = min; i <= max; i++) complexity.push(i)
    delete w._min
    delete w._max
    const steps = optionalInt(w.max_steps)
    if (steps === undefined) delete w.max_steps
    else w.max_steps = steps
    return {
      ...w, effort: w.effort || 'medium', instances: Number(w.instances), complexity,
      retry_model: String(w.retry_model || '').trim(), retry_effort: String(w.retry_effort || '').trim(),
    }
  })
  return profile
}

const profileDirty = computed(() => {
  if (!profileForm.value) return false
  return JSON.stringify(profilePayload(profileForm.value)) !== profileBaseline.value
})

function providerOf(ref = '') {
  return String(ref).split('/')[0] || ''
}
function isLocalProvider(provider) {
  const url = cfg.value?.providers?.[provider]?.base_url || ''
  return /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::|\/|$)/i.test(url)
}
const profileChain = computed(() => {
  const p = profileForm.value
  if (!p) return []
  const source = (store.workspace && profileScope.value === 'workspace') || isWorkspaceOverride(profileName.value)
    ? 'This project' : 'Default for new projects'
  const workers = p.workers || []
  const retries = workers.filter(w => String(w.retry_model || '').trim())
  return [
    { role: 'Chat', model: p.agent?.model || 'Not set', effort: p.agent?.effort || 'medium', source },
    { role: 'Coordinator', model: p.master?.model || p.agent?.model || 'Same as Chat', effort: p.master?.effort || 'high', source },
    { role: 'Workers', model: workers.length ? `${workers.length} ${workers.length === 1 ? 'role' : 'roles'}: ${workers.map(w => w.id).join(', ')}` : 'No workers', effort: '', source },
    { role: 'Retry', model: retries.length ? retries.map(w => `${w.id} → ${w.retry_model}`).join(' · ') : 'Same model and effort as the first attempt', effort: retries.length ? retries.map(w => w.retry_effort || w.effort || 'medium').join(' · ') : '', source },
  ]
})
const externalProviders = computed(() => {
  const p = profileForm.value
  if (!p) return []
  const refs = [p.agent?.model, p.master?.model]
  for (const w of p.workers || []) refs.push(w.model, w.retry_model)
  const names = new Set()
  for (const ref of refs) {
    const provider = providerOf(ref)
    if (provider && cfg.value?.providers?.[provider] && !isLocalProvider(provider)) names.add(provider)
  }
  return [...names].sort()
})
const forecastConcurrency = computed(() => {
  const p = profileForm.value
  if (!p) return ''
  const slots = (p.workers || []).reduce((n, w) => n + Math.max(1, Number(w.instances) || 1), 0)
  const limit = Math.max(1, Number(p.limits?.max_parallel) || 1)
  return `Up to ${Math.min(slots, limit)} concurrent workers (${slots} configured slots, profile limit ${limit}).`
})
const affectedRoles = computed(() => {
  if (!profileDirty.value || !profileBaseline.value) return []
  let before
  try { before = JSON.parse(profileBaseline.value) } catch { return ['Profile'] }
  const after = profilePayload(profileForm.value)
  const roles = []
  if (JSON.stringify(before.agent) !== JSON.stringify(after.agent)) roles.push('Chat')
  if (JSON.stringify(before.master) !== JSON.stringify(after.master)) roles.push('Coordinator')
  if (JSON.stringify(before.workers) !== JSON.stringify(after.workers)) roles.push('Workers')
  if (JSON.stringify(before.limits) !== JSON.stringify(after.limits)) roles.push('Limits')
  return roles.length ? roles : ['Profile']
})
const historyModels = computed(() => {
  const out = new Set()
  for (const ledger of [store.conclave?.run?.ledger, store.state?.session?.ledger]) {
    for (const [name, rec] of Object.entries(ledger?.by_model || {})) {
      if (rec?.requests > 0) out.add(name)
    }
  }
  return [...out]
})

function parsePairs(raw, label) {
  const out = {}
  const lines = String(raw || '').split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line || line.startsWith('#')) continue
    const at = line.indexOf('=')
    if (at <= 0) throw new Error(`${label} line ${i + 1}: use KEY=VALUE`)
    const key = line.slice(0, at).trim()
    if (!key) throw new Error(`${label} line ${i + 1}: key is empty`)
    out[key] = line.slice(at + 1).trim()
  }
  return out
}

function splitCommand(raw) {
  const args = []
  let current = ''
  let quote = ''
  let escaped = false
  for (const ch of String(raw || '').trim()) {
    if (escaped) { current += ch; escaped = false; continue }
    if (ch === '\\' && quote !== "'") { escaped = true; continue }
    if (quote) {
      if (ch === quote) quote = ''
      else current += ch
      continue
    }
    if (ch === '"' || ch === "'") { quote = ch; continue }
    if (/\s/.test(ch)) {
      if (current) { args.push(current); current = '' }
      continue
    }
    current += ch
  }
  if (quote) throw new Error('Command has an unclosed quote.')
  if (escaped) current += '\\'
  if (current) args.push(current)
  return args
}

onMounted(load)
async function loadConfig() {
  cfg.value = await api.config(store.workspace?.id)
  workspaceOverrides.value = cfg.value?.workspace_overrides || []
}
async function load() {
  loading.value = true
  try {
    await loadConfig()
    const activeModel = store.state?.session?.mode === 'conclave' ? store.profile?.master?.model : store.state?.session?.model
    const activeProvider = activeModel?.split('/')[0]
    if (!selected.value) selected.value = cfg.value.providers[activeProvider] ? activeProvider : providers.value[0]?.name || ''
    if (selected.value && cfg.value.providers?.[selected.value]) selectProvider(selected.value)
    defaultProfile.value = cfg.value.default_profile || ''
    if (!profileName.value) profileName.value = (store.workspace && store.profileName) || cfg.value.default_profile || profileNames.value[0] || ''
    if (profileName.value && cfg.value.profiles?.[profileName.value]) loadProfile(profileName.value)
    serverAddress.value = cfg.value.server?.address || ''
    syncSearchConfig(cfg.value)
    if (mcpServers.value.length) selectMCP(mcpServers.value[0].name)
  } catch (e) { configError.value = e.message }
  finally { loading.value = false }
}
async function refresh() {
  await loadConfig()
  if (store.workspace) refreshState().catch(e => toast(e.message, 'error'))
}
function selectProvider(name) {
  editingProvider.value = false
  selected.value = name
  deleteArmed.value = false
  deleteModelArmed.value = ''
  keyArmed.value = false
  clearTimeout(keyTimer)
  configError.value = ''
  keyInput.value = ''
  resetTest()
  const p = cfg.value.providers[name]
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
  configError.value = ''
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
      await refresh()
      toast(st.plan_usage ? 'Signed in with ChatGPT' : 'Signed in, but ChatGPT plan usage was not granted')
      return
    }
    if (st.error) {
      openaiLoginPending.value = false
      openaiLoginError.value = st.error
      stopOpenAIPoll()
      await refresh()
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
    await refresh()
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
    configError.value = 'Enter a provider name without spaces or slashes, an HTTP(S) URL and a positive request limit.'
    return
  }
  if (addingProvider.value && cfg.value.providers[name]) { configError.value = 'That provider already exists. Select it to edit its settings.'; return }
  saving.value = true
  configError.value = ''
  try {
    await api.saveProvider({ name, base_url, max_parallel: providerForm.max_parallel, api_key: keyInput.value.trim() })
    await refresh()
    selectProvider(name)
    toast('Provider saved')
  } catch (e) { configError.value = e.message }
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
  configError.value = ''
  try {
    await api.deleteProvider(selected.value)
    selected.value = ''
    await refresh()
    if (providers.value.length) selectProvider(providers.value[0].name)
    toast('Provider deleted')
  } catch (e) {
    configError.value = e.message
    toast(e.message, 'error')
  }
}
async function clearKey() {
  if (!selected.value) return
  if (!keyArmed.value) {
    keyArmed.value = true
    clearTimeout(keyTimer)
    keyTimer = setTimeout(() => { keyArmed.value = false }, 4000)
    return
  }
  keyArmed.value = false
  clearTimeout(keyTimer)
  try { await api.setKey(selected.value, ''); await refresh(); toast('API key removed') }
  catch (e) { configError.value = e.message; toast(e.message, 'error') }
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
    await refresh()
    toast('Model added: ' + m.id)
    return true
  } catch (e) { configError.value = e.message; toast(e.message, 'error'); return false }
  finally { addingModel.value = '' }
}
async function addManual() {
  const id = manualModel.id.trim()
  const context = Number(manualModel.context)
  const maxOutput = Number(manualModel.max_output)
  if (!id || !Number.isInteger(context) || context < 1 || !Number.isInteger(maxOutput) || maxOutput < 1) {
    configError.value = 'Enter a model ID and positive whole-number token limits.'
    toast(configError.value, 'error')
    return
  }
  if (current.value?.models?.[id]) { configError.value = 'Model already configured'; toast(configError.value, 'error'); return }
  if (await addModel({ id, context, max_output: maxOutput })) manualModel.id = ''
}
async function saveModel(m) {
  const context = Number(m.context)
  const maxOutput = Number(m.max_output)
  if (!Number.isInteger(context) || context < 1 || !Number.isInteger(maxOutput) || maxOutput < 1) {
    configError.value = 'Context and max output must be positive whole numbers.'
    toast(configError.value, 'error')
    return
  }
  try {
    await api.saveModel({ provider: selected.value, model: m.id, context, max_output: maxOutput, tools: m.tools, reasoning: m.reasoning, effort_cap: m.effort })
    await refresh(); toast('Model saved: ' + m.id)
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
}
function validDuration(text) {
  const pattern = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g
  let total = 0
  const rest = String(text).replace(pattern, (_, value, unit) => {
    const scale = { ns: 1e-9, us: 1e-6, µs: 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 }[unit]
    total += Number(value) * scale
    return ''
  })
  return rest === '' && total > 0
}

function validateProfileForm() {
  const p = profileForm.value
  if (!p) return 'No profile selected.'
  if (!p.agent?.model) return 'Choose a default chat model.'
  if (!allModels.value.includes(p.agent.model)) return 'Choose a configured default chat model.'
  if (p.master?.model && !allModels.value.includes(p.master.model)) return 'Choose a configured coordinator model.'
  const parallel = Number(p.limits?.max_parallel)
  const iterations = Number(p.limits?.max_iterations)
  if (!Number.isInteger(parallel) || parallel < 1) return 'Max parallel must be a positive whole number.'
  if (!Number.isInteger(iterations) || iterations < 1) return 'Max iterations must be a positive whole number.'
  for (const [label, value] of [['Agent max steps', p.agent?.max_steps], ['Coordinator max steps', p.master?.max_steps]]) {
    if (value === '' || value === null || value === undefined) continue
    const n = Number(value)
    if (!Number.isInteger(n) || n < 1) return `${label} must be a positive whole number or blank.`
  }
  for (const [label, value] of [['First token timeout', p.timeouts?.first_token], ['Stream idle timeout', p.timeouts?.idle]]) {
    const text = String(value || '').trim()
    if (text && !validDuration(text)) return `${label} must be a positive duration such as 180s.`
  }
  const ids = new Set()
  for (const w of (p.workers || [])) {
    const id = String(w.id || '').trim()
    if (!id) return 'Every worker needs a role.'
    if (ids.has(id)) return `Worker role “${id}” is duplicated.`
    ids.add(id)
    if (!w.model || !allModels.value.includes(w.model)) return `Worker “${id}” needs a configured model.`
    const min = Number(w._min || 1)
    const max = Number(w._max || 5)
    if (!Number.isInteger(min) || !Number.isInteger(max) || min < 1 || max > 5 || min > max) {
      return `Worker “${id}”: min complexity cannot exceed max complexity.`
    }
    const instances = Number(w.instances)
    if (!Number.isInteger(instances) || instances < 1) return `Worker “${id}”: instances must be a positive whole number.`
    if (w.max_steps !== '' && w.max_steps !== null && w.max_steps !== undefined) {
      const n = Number(w.max_steps)
      if (!Number.isInteger(n) || n < 1) return `Worker “${id}”: max steps must be a positive whole number or blank.`
    }
  }
  return ''
}

function loadProfile(name, force = false) {
  if (!force && profileDirty.value && profileName.value !== name &&
      !confirm(`Discard unsaved changes to profile “${profileName.value}”?`)) return false
  deleteArmed.value = false
  clearTimeout(profileTimer)
  profileName.value = name
  profileScope.value = isWorkspaceOverride(name) || (store.workspace && name === store.profileName) ? 'workspace' : 'global'
  const src = cfg.value?.profiles?.[name]
  if (!src) { profileForm.value = null; profileBaseline.value = ''; return true }
  const p = JSON.parse(JSON.stringify(src))
  p.agent ||= { model: allModels.value[0] || '', effort: 'medium' }
  p.master ||= { model: allModels.value[0] || '', effort: 'high' }
  p.workers ||= []
  p.timeouts ||= {}
  p.limits ||= { max_parallel: 8, max_iterations: 6 }
  p.agent.effort ||= 'medium'
  p.master.effort ||= 'high'
  p.workers.forEach(w => {
    w._min = w.complexity?.[0] || 1
    w._max = w.complexity?.[w.complexity.length - 1] || 5
    w.instances = w.instances || 1
    w.effort ||= 'medium'
    w.retry_model ||= ''
    w.retry_effort ||= ''
  })
  profileForm.value = p
  profileBaseline.value = JSON.stringify(profilePayload(p))
  return true
}
function addWorker() {
  if (!profileForm.value) return
  const used = new Set(profileForm.value.workers.map(w => w.id))
  let id = workerRoleOptions.find(x => !used.has(x))
  if (!id) {
    let n = profileForm.value.workers.length + 1
    while (used.has('worker-' + n)) n++
    id = 'worker-' + n
  }
  profileForm.value.workers.push({ id, model: allModels.value[0] || '', effort: 'medium', retry_model: '', retry_effort: '', instances: 1, _min: 1, _max: 3 })
}
function removeWorker(i) { profileForm.value.workers.splice(i, 1) }
async function createProfile() {
  const name = newProfileName.value.trim()
  configError.value = ''
  if (!name) { configError.value = 'Profile name is required.'; return }
  if (cfg.value.profiles?.[name]) { configError.value = 'Profile name already exists.'; return }
  if (!allModels.value.length) { configError.value = 'Add a provider and model before creating a profile.'; return }
  if (profileDirty.value && profileName.value && !confirm(`Discard unsaved changes to profile “${profileName.value}”?`)) return
  const saved = cfg.value.profiles?.[profileName.value]
  const template = saved
    ? JSON.parse(JSON.stringify(saved))
    : { agent: { model: allModels.value[0], effort: 'medium' }, master: { model: allModels.value[0], effort: 'high' }, workers: [], limits: { max_parallel: 8, max_iterations: 6 } }
  template.agent ||= { model: allModels.value[0], effort: 'medium' }
  template.master ||= { model: allModels.value[0], effort: 'high' }
  template.workers ||= []
  template.limits ||= { max_parallel: 8, max_iterations: 6 }
  if (!template.agent.model) template.agent.model = allModels.value[0]
  if (!template.master.model) template.master.model = allModels.value[0]
  creatingProfile.value = true
  try {
    await api.saveProfile(name, template)
    await refresh()
    newProfileName.value = ''
    loadProfile(name, true)
    toast('Profile created')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { creatingProfile.value = false }
}
async function saveDefaultProfile() {
  const value = defaultProfile.value
  const previous = cfg.value?.default_profile || ''
  if (!value || value === previous) return
  savingDefault.value = true
  configError.value = ''
  try {
    await api.setDefaultProfile(value)
    await refresh()
    defaultProfile.value = cfg.value.default_profile || value
    toast('Global default profile: ' + value)
  } catch (e) {
    defaultProfile.value = previous
    configError.value = e.message
    toast(e.message, 'error')
  } finally { savingDefault.value = false }
}
async function saveProfile() {
  if (!profileForm.value || !profileName.value || savingProfile.value) return
  configError.value = ''
  const error = validateProfileForm()
  if (error) { configError.value = error; toast(error, 'error'); return }
  const profile = profilePayload(profileForm.value)
  const workspaceId = store.workspace && profileScope.value === 'workspace' ? store.workspace.id : ''
  savingProfile.value = true
  try {
    await api.saveProfile(profileName.value, profile, workspaceId)
    await refresh()
    loadProfile(profileName.value, true)
    toast('Profile saved')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingProfile.value = false }
}
async function removeProfile() {
  if (!profileName.value) return
  if (profileName.value === cfg.value.default_profile) {
    configError.value = 'The default profile cannot be deleted. Set another global default first.'
    return
  }
  if (!deleteArmed.value) {
    deleteArmed.value = true
    clearTimeout(profileTimer)
    profileTimer = setTimeout(() => { deleteArmed.value = false }, 4000)
    return
  }
  deleteArmed.value = false
  clearTimeout(profileTimer)
  savingProfile.value = true
  configError.value = ''
  try {
    const workspaceId = store.workspace && profileScope.value === 'workspace' ? store.workspace.id : ''
    await api.deleteProfile(profileName.value, workspaceId)
    await refresh()
    loadProfile((store.workspace && store.profileName) || cfg.value.default_profile, true)
    toast('Profile deleted')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingProfile.value = false }
}

async function removeModel(m) {
  if (deleteModelArmed.value !== m.id) {
    deleteModelArmed.value = m.id
    clearTimeout(deleteTimer)
    deleteTimer = setTimeout(() => { deleteModelArmed.value = '' }, 4000)
    return
  }
  deleteModelArmed.value = ''
  configError.value = ''
  try {
    await api.deleteModel(selected.value, m.id)
    await refresh()
    toast('model removed')
  } catch (e) {
    configError.value = e.message
    toast(e.message, 'error')
  }
}

function selectMCP(name) {
  const m = cfg.value?.mcp?.[name]
  if (!m) return
  clearTimeout(mcpTimer)
  mcpEditing.value = name
  mcpDeleteArmed.value = ''
  configError.value = ''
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
  configError.value = ''
  mcpEditing.value = '__new__'
  Object.assign(mcpForm, { name: '', type: 'stdio', url: '', command: '', headers: '', environment: '', enabled: true })
}
async function saveMCP() {
  if (savingMCP.value) return
  configError.value = ''
  const name = mcpForm.name.trim()
  if (!name) {
    configError.value = 'MCP server name is required.'
    toast(configError.value, 'error')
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
    configError.value = e.message
    toast(e.message, 'error')
    return
  }
  savingMCP.value = true
  try {
    await api.saveMCP({
      name, type: mcpForm.type, url: mcpForm.type === 'http' ? mcpForm.url.trim() : '', command,
      headers, environment, enabled: mcpForm.enabled,
    })
    await refresh()
    selectMCP(name)
    toast('MCP server saved')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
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
  configError.value = ''
  try {
    await api.deleteMCP(name)
    mcpEditing.value = ''
    await refresh()
    if (mcpServers.value.length) selectMCP(mcpServers.value[0].name)
    toast('MCP server deleted')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingMCP.value = false }
}
async function saveServerConfig() {
  if (savingServer.value) return
  const address = serverAddress.value.trim()
  const match = address.match(/^(\[[\dA-Fa-f:]+\]|[^\s:]*):(\d+)$/)
  const port = match ? Number(match[2]) : 0
  if (!match || !Number.isInteger(port) || port < 1 || port > 65535) {
    configError.value = 'Enter a listen address as HOST:PORT, for example 127.0.0.1:8787.'
    return
  }
  savingServer.value = true
  configError.value = ''
  try {
    await api.saveServer({ address })
    await refresh()
    serverAddress.value = cfg.value?.server?.address || address
    toast('Server address saved. Restart conclave serve to apply.')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingServer.value = false }
}
async function saveSearchConfig() {
  if (savingSearch.value) return
  configError.value = ''
  const maxResults = Number(searchForm.max_results)
  const baseURL = searchForm.base_url.trim()
  if (!Number.isInteger(maxResults) || maxResults < 1 || maxResults > 20) {
    configError.value = 'Max results must be a whole number between 1 and 20.'
    return
  }
  if (searchForm.provider === 'searxng' && !/^https?:\/\/\S+$/i.test(baseURL)) {
    configError.value = 'Enter an HTTP(S) base URL for SearXNG.'
    return
  }
  savingSearch.value = true
  try {
    await api.saveSearch({
      provider: searchForm.provider,
      api_key: searchForm.provider === 'searxng' ? '' : searchForm.api_key.trim(),
      base_url: searchForm.provider === 'searxng' ? baseURL : '',
      max_results: maxResults,
    })
    await refresh()
    syncSearchConfig(cfg.value)
    toast('Search settings saved')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingSearch.value = false }
}
async function clearSearchKey() {
  if (savingSearch.value || !cfg.value?.search?.has_key) return
  if (!searchKeyArmed.value) {
    searchKeyArmed.value = true
    clearTimeout(keyTimer)
    keyTimer = setTimeout(() => { searchKeyArmed.value = false }, 4000)
    return
  }
  searchKeyArmed.value = false
  clearTimeout(keyTimer)
  savingSearch.value = true
  configError.value = ''
  try {
    await api.clearSearchKey()
    await refresh()
    syncSearchConfig(cfg.value)
    toast('Search API key removed')
  } catch (e) { configError.value = e.message; toast(e.message, 'error') }
  finally { savingSearch.value = false }
}
</script>

<template>
  <section class="config-shell">
    <div class="config-top">
      <nav class="config-tabs" aria-label="Settings sections">
        <button v-for="[id, label, icon] in sections" :key="id" :aria-current="tab === id ? 'page' : undefined" :class="{ active: tab === id }" @click="tab = id">
          <component :is="icon"/>{{ label }}
        </button>
      </nav>
      <header class="page-head settings-head">
        <div><h2>{{ tab === 'providers' ? 'Providers & models' : section[1] }}</h2><p>{{ section[3] }}</p></div>
        <button v-if="tab === 'providers' && !addingProvider && cfg" class="btn primary" @click="startAdd"><Plus/> Add provider</button>
      </header>
    </div>

    <div class="config-body">
      <div v-if="configError" class="config-error" role="alert"><span>{{ configError }}</span><button @click="configError = ''">×</button></div>
      <div v-if="loading" class="muted">Loading settings…</div>
      <button v-else-if="!cfg" class="btn" @click="load">Retry</button>
      <template v-else>

    <div v-if="tab === 'profiles'" class="config-grid">
      <aside class="profile-side">
        <div v-if="store.workspace" class="field">
          <span>Active in {{ store.workspace.project?.name }}</span>
          <AppSelect :model-value="store.profileName" :options="store.profiles" :disabled="store.busy || profileSwitching"
            aria-label="Active workspace profile" @change="selectWorkspaceProfile" />
          <small v-if="store.busy">Wait for active work to finish before switching profiles.</small>
          <small v-else>Switching resets the chat model and reasoning effort to this profile’s defaults.</small>
        </div>
        <div class="field">
          <span>Global default profile</span>
          <AppSelect v-model="defaultProfile" :options="globalProfileNames" :disabled="savingDefault"
            aria-label="Global default profile" @change="saveDefaultProfile" />
          <small>Used by workspaces without their own profile.</small>
        </div>
        <div class="profile-section">
          <div class="profile-section-head"><span>Profiles</span><em>{{ profileNames.length }}</em></div>
          <button v-for="p in profileNames" :key="p" :class="['profile-item', { active: profileName === p }]" @click="loadProfile(p)">
            <span class="profile-item-head">
              <span class="provider-name">{{ p }}</span>
              <span v-if="p === cfg.default_profile" class="mini-badge accent">Default</span>
              <span v-if="store.workspace && p === store.profileName" class="mini-badge">Active</span>
              <span v-if="isWorkspaceOverride(p)" class="mini-badge" title="Defined in this workspace's .conclave/config.yaml">Workspace</span>
            </span>
            <small>{{ cfg.profiles?.[p]?.agent?.model || 'No chat model' }}</small>
          </button>
        </div>
        <div class="field new-profile-field">
          <span>New profile</span>
          <div class="new-profile">
            <input v-model="newProfileName" placeholder="Profile name" :disabled="creatingProfile" @keyup.enter="createProfile" />
            <button class="btn small" :disabled="creatingProfile || !newProfileName.trim()" @click="createProfile"><Plus/>{{ creatingProfile ? 'Adding…' : 'Add' }}</button>
          </div>
          <small>Starts from the currently selected profile’s saved settings.</small>
        </div>
      </aside>

      <div v-if="profileForm" class="config-editor">
        <section class="editor-card profile-chain-card" aria-label="Next run model chain">
          <div class="chain-head">
            <div><h3>Next run model chain</h3><p class="muted">What a new Chat or Team run will use. History is shown separately.</p></div>
            <span class="mini-badge accent">{{ (store.workspace && profileScope === 'workspace') || isWorkspaceOverride(profileName) ? 'For this project' : 'Default for new projects' }}</span>
          </div>
          <div class="profile-chain">
            <div v-for="item in profileChain" :key="item.role" class="chain-step">
              <span>{{ item.role }}</span>
              <b :title="item.model">{{ item.model }}</b>
              <small v-if="item.effort">{{ item.effort }} · {{ item.source }}</small>
              <small v-else>{{ item.source }}</small>
            </div>
          </div>
          <p class="chain-forecast">{{ forecastConcurrency }}</p>
          <p v-if="externalProviders.length" class="chain-external">External transmission: code, files and conversation context are sent to <b>{{ externalProviders.join(', ') }}</b>.</p>
          <p v-if="historyModels.length" class="chain-history">Recorded in history (not the next-run setting): <code v-for="m in historyModels" :key="m">{{ m }}</code></p>
        </section>
        <details v-if="cfg.permissions?.length" class="editor-card policy-panel" :open="permissionConflicts > 0">
          <summary>Effective permissions
            <span v-if="permissionConflicts">{{ permissionConflicts }} workspace {{ permissionConflicts === 1 ? 'override' : 'overrides' }} blocked</span>
          </summary>
          <p>These settings apply across profiles. They control individual tools. Project code runs with your system access.</p>
          <dl>
            <div v-for="p in cfg.permissions" :key="p.name" :data-permission="p.name">
              <dt>{{ permissionNames[p.name] || p.name }}</dt>
              <dd>{{ p.value }} · {{ p.source }}</dd>
              <dd v-if="p.requested" class="policy-conflict">Workspace requested {{ p.requested }}. The {{ p.source }} limit takes precedence.</dd>
            </div>
          </dl>
          <p v-if="cfg.permissions.some(p => p.value === 'ask')">Interactive approval is unavailable. Use deny to block a tool.</p>
        </details>
        <div class="editor-card">
          <div class="editor-head">
            <div><h3>{{ profileName }} <span v-if="profileDirty" class="dirty-pill">Unsaved changes</span></h3><p class="muted">Model routing and worker limits</p></div>
            <button v-if="profileName !== cfg.default_profile" class="btn ghost danger" :disabled="savingProfile" @click="removeProfile">{{ deleteArmed ? 'Confirm delete' : 'Delete profile' }}</button>
          </div>
          <div v-if="store.workspace" class="profile-scope-row" role="group" aria-label="Where to save this profile">
            <button type="button" :class="{ active: profileScope === 'workspace' }" :aria-pressed="profileScope === 'workspace'" @click="profileScope = 'workspace'">For this project</button>
            <button type="button" :class="{ active: profileScope === 'global' }" :aria-pressed="profileScope === 'global'" @click="profileScope = 'global'">Default for new projects</button>
            <small>{{ profileScope === 'workspace' ? 'Saves to this workspace .conclave/config.yaml; other projects are unchanged.' : 'Updates the global profile; projects without an override inherit it.' }}</small>
          </div>
          <div v-if="isWorkspaceOverride(profileName)" class="workspace-override-note">
            <b>Workspace override</b>
            <span>Defined in this workspace's <code>.conclave/config.yaml</code>. Saving updates the workspace copy; other workspaces keep the global profile.</span>
          </div>
          <div class="form-row">
            <div class="field"><span>Default chat model</span><AppSelect v-model="profileForm.agent.model" :options="allModels" aria-label="Default chat model" /></div>
            <div class="field"><span>Agent effort</span><AppSelect v-model="profileForm.agent.effort" :options="effortOptions" aria-label="Agent effort" /></div>
          </div>
          <div class="form-row">
            <div class="field"><span>Team coordinator model</span><AppSelect v-model="profileForm.master.model" :options="coordinatorModelOptions" aria-label="Team coordinator model" /></div>
            <div class="field"><span>Coordinator effort</span><AppSelect v-model="profileForm.master.effort" :options="effortOptions" aria-label="Coordinator effort" /></div>
          </div>
          <details class="advanced-settings"><summary>Limits and timeouts</summary>
          <div class="form-row">
            <label class="field"><span>Max parallel</span><input v-model.number="profileForm.limits.max_parallel" type="number" min="1" /></label>
            <label class="field"><span>Max iterations</span><input v-model.number="profileForm.limits.max_iterations" type="number" min="1" /></label>
          </div>
          <div class="form-row">
            <label class="field"><span>Agent max steps</span><input v-model.number="profileForm.agent.max_steps" type="number" min="1" placeholder="120" /></label>
            <label class="field"><span>Coordinator max steps</span><input v-model.number="profileForm.master.max_steps" type="number" min="1" placeholder="120" /></label>
          </div>
          <div class="form-row">
            <label class="field"><span>First token timeout</span><input v-model="profileForm.timeouts.first_token" placeholder="180s" /></label>
            <label class="field"><span>Stream idle timeout</span><input v-model="profileForm.timeouts.idle" placeholder="180s" /></label>
          </div>
          </details>
        </div>

        <div class="editor-card">
          <div class="editor-head"><div><h3>Workers</h3><p class="muted">Complexity ranges decide which tasks each worker can claim.</p></div><button class="btn small" :disabled="!allModels.length" @click="addWorker">+ Add worker</button></div>
          <div class="worker-list">
            <div v-for="(w, i) in profileForm.workers" :key="i" class="worker-row">
              <div class="field"><span>Worker role</span><AppSelect v-model="w.id" :options="workerIDs" aria-label="Worker role" /></div>
              <div class="field wide"><span>Model</span><AppSelect v-model="w.model" :options="allModels" aria-label="Worker model" /></div>
              <div class="field"><span>Effort</span><AppSelect v-model="w.effort" :options="effortOptions" aria-label="Worker effort" /></div>
              <div class="field"><span>Min C</span><AppSelect v-model="w._min" :options="complexityOptions" aria-label="Min complexity" /></div>
              <div class="field"><span>Max C</span><AppSelect v-model="w._max" :options="complexityOptions" aria-label="Max complexity" /></div>
              <label class="field"><span>Instances</span><input v-model.number="w.instances" type="number" min="1" /></label>
              <label class="field"><span>Max steps</span><input v-model.number="w.max_steps" type="number" min="1" placeholder="120" /></label>
              <div class="field wide"><span>Retry model</span><AppSelect v-model="w.retry_model" :options="retryModelOptions" aria-label="Retry model" /></div>
              <div class="field"><span>Retry effort</span><AppSelect v-model="w.retry_effort" :options="retryEffortOptions" aria-label="Retry effort" /></div>
              <button class="btn small ghost danger" :aria-label="`Remove worker ${w.id}`" :title="`Remove worker ${w.id}`" @click="removeWorker(i)">×</button>
            </div>
          </div>
          <p v-if="!allModels.length" class="config-note">Add a provider and at least one model before configuring workers.</p>
        </div>
        <div class="save-profile">
          <button class="btn primary" :disabled="savingProfile || !profileDirty" @click="saveProfile">{{ savingProfile ? 'Saving…' : (profileScope === 'workspace' && store.workspace ? 'Save for this project' : 'Save profile') }}</button>
          <span class="muted">{{ profileDirty ? 'Unsaved changes · affects: ' + affectedRoles.join(', ') : 'All changes saved' }}</span>
        </div>
      </div>
      <div v-else class="config-empty"><span>◇</span><h3>No profile selected</h3><p>Create a profile to configure models and workers.</p></div>
    </div>

    <div v-if="tab === 'providers'" class="config-grid">
      <aside class="provider-side">
        <button v-for="p in providers" :key="p.name" :disabled="saving" :class="['provider-item', { active: selected === p.name }]" @click="selectProvider(p.name)">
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

    <div v-if="tab === 'mcp'" class="config-grid">
      <aside class="provider-side">
        <button v-for="m in mcpServers" :key="m.name" :class="['provider-item', { active: mcpEditing === m.name }]" @click="selectMCP(m.name)">
          <span class="provider-name">{{ m.name }}</span>
          <small>{{ m.type }} · {{ m.enabled === false ? 'disabled' : 'enabled' }}</small>
        </button>
        <button class="provider-item add" @click="newMCP">＋ Add MCP server</button>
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

    <div v-if="tab === 'search'" class="config-grid">
      <aside class="provider-side">
        <button v-for="p in searchProviders" :key="p.id" type="button" :disabled="savingSearch"
          :class="['provider-item', { active: searchForm.provider === p.id }]" @click="searchForm.provider = p.id">
          <span class="provider-name">{{ p.label }}</span>
          <small>{{ p.hint }}</small>
        </button>
      </aside>
      <div class="config-editor">
        <div class="editor-card">
          <div class="editor-head">
            <div><h3>{{ activeSearchProvider.label }}</h3><p class="muted">{{ activeSearchProvider.description }}</p></div>
          </div>
          <label v-if="searchForm.provider !== 'searxng'" class="field"><span>API key</span>
            <input v-model="searchForm.api_key" autocomplete="new-password" type="password" :placeholder="cfg.search?.has_key ? 'Leave blank to keep the saved key' : 'API key'"/>
            <small v-if="cfg.search?.has_key">Saved key: {{ cfg.search.masked_key }}</small>
            <small v-else>Required for this provider. Keys are stored only in the global config.</small>
          </label>
          <label v-else class="field"><span>Base URL (SearXNG)</span><input v-model="searchForm.base_url" placeholder="http://127.0.0.1:8080" /><small>SearXNG does not need an API key.</small></label>
          <label class="field short"><span>Max results</span><input v-model.number="searchForm.max_results" type="number" min="1" max="20" /></label>
          <p class="config-note">Agents use this provider for the native web search tool.</p>
          <div class="editor-actions">
            <button class="btn primary" :disabled="savingSearch || !searchDirty" @click="saveSearchConfig">{{ savingSearch ? 'Saving…' : 'Save search settings' }}</button>
            <button v-if="cfg.search?.has_key" class="btn small ghost danger" :disabled="savingSearch" @click="clearSearchKey">{{ searchKeyArmed ? 'Confirm removal' : 'Remove API key' }}</button>
          </div>
        </div>
      </div>
    </div>

    <div v-if="tab === 'server'" class="config-grid">
      <aside class="provider-side">
        <div class="provider-item static active">
          <span class="provider-name">Web server</span>
          <small>Saved: {{ cfg.server?.address || '127.0.0.1:8787' }}</small>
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
    </div>
  </section>
</template>
