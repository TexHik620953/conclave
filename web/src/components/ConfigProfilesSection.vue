<script setup>
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { Plus } from '@lucide/vue'
import { api } from '../api'
import { store, toast, switchProfile } from '../store'
import { profilePayload, validDuration } from '../configForm'
import AppSelect from './AppSelect.vue'

const props = defineProps({
  cfg: { type: Object, default: null },
  reload: { type: Function, required: true },
})
const emit = defineEmits(['error'])
async function selectWorkspaceProfile(next) {
  const previous = store.profileName
  if (!next || next === previous) return
  if (profileDirty.value && profileName.value !== next && !confirm(`Discard unsaved changes to profile “${profileName.value}”?`)) return
  profileSwitching.value = true
  try {
    if (await switchProfile(next)) loadProfile(next, true)
  } finally { profileSwitching.value = false }
}

const profileName = ref('')
const defaultProfile = ref('')
const permissionNames = {
  shell: 'Shell', write: 'File writes', outside_cwd: 'Outside workspace',
  network: 'Network', allow_private_network: 'Private network', yolo: 'YOLO flag',
}
const workspaceOverrides = computed(() => props.cfg?.workspace_overrides || [])
const permissionConflicts = computed(() => props.cfg?.permissions?.filter(p => p.requested).length || 0)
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
const deleteArmed = ref(false)
let profileTimer = null

const profileNames = computed(() => Object.keys(props.cfg?.profiles || {}).sort())
const globalProfileNames = computed(() => (props.cfg?.global_profiles?.length ? [...props.cfg.global_profiles] : profileNames.value).sort())
function isWorkspaceOverride(name) { return workspaceOverrides.value.includes(name) }
const projectScope = computed(() => !!store.workspace && profileScope.value === 'workspace')
const canDelete = computed(() => projectScope.value
  ? isWorkspaceOverride(profileName.value) && (globalProfileNames.value.includes(profileName.value) || profileName.value !== store.profileName)
  : profileName.value !== defaultProfile.value && globalProfileNames.value.includes(profileName.value))
watch(projectScope, () => { deleteArmed.value = false })
const allModels = computed(() => {
  const out = []
  for (const p of Object.values(props.cfg?.providers || {})) {
    for (const id of Object.keys(p.models || {})) out.push(p.name + '/' + id)
  }
  return out.sort()
})
const coordinatorModelOptions = computed(() => [{ value: '', label: 'Same as chat model' }, ...allModels.value])
const retryModelOptions = computed(() => [{ value: '', label: 'Same as model' }, ...allModels.value.map(m => ({ value: m, label: m }))])
const retryEffortOptions = computed(() => [{ value: '', label: 'Same effort' }, ...effortOptions.map(e => ({ value: e, label: e }))])

const profileDirty = computed(() => {
  if (!profileForm.value) return false
  return JSON.stringify(profilePayload(profileForm.value)) !== profileBaseline.value
})

function providerOf(ref = '') {
  return String(ref).split('/')[0] || ''
}
function isLocalProvider(provider) {
  const url = props.cfg?.providers?.[provider]?.base_url || ''
  return /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::|\/|$)/i.test(url)
}
const activeProfile = computed(() => profileName.value === (store.workspace ? store.profileName : defaultProfile.value))
function retryLabel(worker) {
  const model = worker.retry_model || worker.model
  const effort = worker.retry_effort || worker.effort
  return model === worker.model && effort === worker.effort ? 'Same as first attempt' : `${model} · ${effort}`
}
const externalProviders = computed(() => {
  const p = profileForm.value
  if (!p) return []
  const refs = [p.agent?.model, p.master?.model]
  for (const w of p.workers || []) refs.push(w.model, w.retry_model)
  const names = new Set()
  for (const ref of refs) {
    const provider = providerOf(ref)
    if (provider && props.cfg?.providers?.[provider] && !isLocalProvider(provider)) names.add(provider)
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
  const src = props.cfg?.profiles?.[name]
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
  emit('error', '')
  if (!name) { emit('error', 'Profile name is required.'); return }
  if (props.cfg.profiles?.[name]) { emit('error', 'Profile name already exists.'); return }
  if (!allModels.value.length) { emit('error', 'Add a provider and model before creating a profile.'); return }
  if (profileDirty.value && profileName.value && !confirm(`Discard unsaved changes to profile “${profileName.value}”?`)) return
  const saved = props.cfg.profiles?.[profileName.value]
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
    await props.reload(); await nextTick()
    newProfileName.value = ''
    loadProfile(name, true)
    toast('Profile created')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { creatingProfile.value = false }
}
async function saveDefaultProfile() {
  const value = defaultProfile.value
  const previous = props.cfg?.default_profile || ''
  if (!value || value === previous) return
  savingDefault.value = true
  emit('error', '')
  try {
    await api.setDefaultProfile(value)
    await props.reload(); await nextTick()
    defaultProfile.value = props.cfg.default_profile || value
    toast('Global default profile: ' + value)
  } catch (e) {
    defaultProfile.value = previous
    emit('error', e.message)
    toast(e.message, 'error')
  } finally { savingDefault.value = false }
}
async function saveProfile() {
  if (!profileForm.value || !profileName.value || savingProfile.value) return
  emit('error', '')
  const error = validateProfileForm()
  if (error) { emit('error', error); toast(error, 'error'); return }
  const profile = profilePayload(profileForm.value)
  const workspaceId = projectScope.value ? store.workspace.id : ''
  savingProfile.value = true
  try {
    await api.saveProfile(profileName.value, profile, workspaceId)
    await props.reload(); await nextTick()
    loadProfile(profileName.value, true)
    toast('Profile saved')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingProfile.value = false }
}
async function removeProfile() {
  if (!canDelete.value || savingProfile.value) return
  if (!deleteArmed.value) {
    deleteArmed.value = true
    clearTimeout(profileTimer)
    profileTimer = setTimeout(() => { deleteArmed.value = false }, 4000)
    return
  }
  deleteArmed.value = false
  clearTimeout(profileTimer)
  savingProfile.value = true
  emit('error', '')
  try {
    const workspaceId = projectScope.value ? store.workspace.id : ''
    await api.deleteProfile(profileName.value, workspaceId)
    await props.reload(); await nextTick()
    const active = store.workspace && store.profileName
    loadProfile(active && props.cfg.profiles[active] ? active : props.cfg.default_profile, true)
    toast(workspaceId ? 'Project override removed' : 'Profile deleted')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingProfile.value = false }
}


watch(() => props.cfg, config => {
  if (!config) return
  defaultProfile.value = config.default_profile || ''
  if (!profileName.value) profileName.value = (store.workspace && store.profileName) || config.default_profile || profileNames.value[0] || ''
  if (profileName.value && config.profiles?.[profileName.value] && !profileForm.value) loadProfile(profileName.value, true)
}, { immediate: true })
onBeforeUnmount(() => clearTimeout(profileTimer))
</script>

<template><div class="config-grid">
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
          <button v-for="p in profileNames" :key="p" :aria-pressed="profileName === p" :class="['profile-item', { active: profileName === p }]" @click="loadProfile(p)">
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
            <div><h3>Models for {{ profileName }}</h3><p class="muted">{{ profileDirty ? 'Preview of unsaved changes' : activeProfile ? 'Used for new conversations' : 'Select this profile to use it for new conversations' }}</p></div>
            <span class="mini-badge accent">{{ isWorkspaceOverride(profileName) ? 'Project override' : 'Global profile' }}</span>
          </div>
          <div class="profile-chain">
            <div class="chain-step"><span>Chat</span><b>{{ profileForm.agent.model || 'Not set' }} · {{ profileForm.agent.effort }}</b></div>
            <div class="chain-step"><span>Coordinator</span><b>{{ profileForm.master.model || profileForm.agent.model || 'Not set' }} · {{ profileForm.master.effort }}</b></div>
          </div>
          <table v-if="profileForm.workers.length" class="worker-routes">
            <thead><tr><th scope="col">Workers</th><th scope="col">First attempt</th><th scope="col">Retry</th></tr></thead>
            <tbody>
              <tr v-for="(w, i) in profileForm.workers" :key="i" class="worker-route">
                <th scope="row">{{ w.id }} <small>C{{ w._min }}–{{ w._max }}</small></th>
                <td>{{ w.model }} · {{ w.effort }}</td>
                <td>{{ retryLabel(w) }}</td>
              </tr>
            </tbody>
          </table>
          <p v-else class="muted">No workers configured.</p>
          <p class="chain-forecast">{{ forecastConcurrency }}</p>
          <p v-if="externalProviders.length" class="chain-external">External transmission: code, files and conversation context are sent to <b>{{ externalProviders.join(', ') }}</b>.</p>
          <p v-if="historyModels.length" class="chain-history">Conversation history: <code v-for="m in historyModels" :key="m">{{ m }}</code></p>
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
            <button v-if="canDelete" class="btn ghost danger" :disabled="savingProfile" @click="removeProfile">{{ deleteArmed ? 'Confirm delete' : projectScope ? 'Remove override' : 'Delete profile' }}</button>
          </div>
          <div v-if="store.workspace" class="profile-scope-row" role="group" aria-label="Where to save this profile">
            <button type="button" :class="{ active: projectScope }" :aria-pressed="projectScope" :disabled="savingProfile" @click="profileScope = 'workspace'">For this project</button>
            <button type="button" :class="{ active: !projectScope }" :aria-pressed="!projectScope" :disabled="savingProfile" @click="profileScope = 'global'">Global profile</button>
            <small>{{ projectScope ? 'Saves to this project’s .conclave/config.yaml.' : 'Updates this profile in all projects without an override. The global default selection stays the same.' }}</small>
          </div>
          <div v-if="isWorkspaceOverride(profileName)" class="workspace-override-note">
            <b>Workspace override</b>
            <span>{{ projectScope ? 'This project has its own copy of this profile.' : 'The form shows this project’s copy. Saving it globally leaves the project override in place.' }}</span>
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
              <div class="field wide"><span>Worker role</span><AppSelect v-model="w.id" :options="workerIDs" aria-label="Worker role" /></div>
              <button class="btn small ghost danger" :aria-label="`Remove worker ${w.id}`" @click="removeWorker(i)">Remove</button>
              <div class="field wide"><span>Model</span><AppSelect v-model="w.model" :options="allModels" aria-label="Worker model" /></div>
              <div class="field"><span>Effort</span><AppSelect v-model="w.effort" :options="effortOptions" aria-label="Worker effort" /></div>
              <div class="field wide"><span>Retry model</span><AppSelect v-model="w.retry_model" :options="retryModelOptions" aria-label="Retry model" /></div>
              <div class="field"><span>Retry effort</span><AppSelect v-model="w.retry_effort" :options="retryEffortOptions" aria-label="Retry effort" /></div>
              <div class="worker-limits">
                <div class="field"><span>Min C</span><AppSelect v-model="w._min" :options="complexityOptions" aria-label="Min complexity" /></div>
                <div class="field"><span>Max C</span><AppSelect v-model="w._max" :options="complexityOptions" aria-label="Max complexity" /></div>
                <label class="field"><span>Instances</span><input v-model.number="w.instances" type="number" min="1" /></label>
                <label class="field"><span>Max steps</span><input v-model.number="w.max_steps" type="number" min="1" placeholder="120" /></label>
              </div>
            </div>
          </div>
          <p v-if="!allModels.length" class="config-note">Add a provider and at least one model before configuring workers.</p>
        </div>
        <div class="save-profile">
          <button class="btn primary" :disabled="savingProfile || !profileDirty" @click="saveProfile">{{ savingProfile ? 'Saving…' : projectScope ? 'Save for this project' : store.workspace ? 'Save globally' : 'Save profile' }}</button>
          <span class="muted">{{ profileDirty ? 'Unsaved changes · affects: ' + affectedRoles.join(', ') : 'All changes saved' }}</span>
        </div>
      </div>
      <div v-else class="config-empty"><span>◇</span><h3>No profile selected</h3><p>Create a profile to configure models and workers.</p></div>
    </div>

    </template>
