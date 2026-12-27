<script setup>
import { computed, inject, nextTick, ref, watch } from 'vue'
import { ChevronDown, Globe, MessageSquare, ShieldCheck, SlidersHorizontal, Users } from '@lucide/vue'
import { api } from '../api'
import { store, switchProfile } from '../store'
import { effortLabel, profilePayload, validDuration } from '../configForm'
import { workerAccess, workflowProfile, workflows } from '../workflows'
import AppDialog from './AppDialog.vue'
import AppSelect from './AppSelect.vue'
import ConfigEffort from './ConfigEffort.vue'
import ConfigWorkers from './ConfigWorkers.vue'

const props = defineProps({ cfg: Object })
const { ask, canLeave, update, busy, error } = inject('settings')
const names = computed(() => Object.keys(props.cfg.profiles).sort())
const globals = computed(() => props.cfg.global_profiles)
const active = computed(() => store.workspace ? store.profileName : props.cfg.default_profile)
const modelInfo = computed(() => Object.fromEntries(Object.entries(props.cfg.providers).flatMap(([name, p]) =>
  Object.entries(p.models || {}).map(([id, m]) => [`${name}/${id}`, m]))))
const models = computed(() => Object.keys(modelInfo.value).sort())
const permissionNames = {
  shell: 'Shell', write: 'File writes', outside_cwd: 'Outside workspace',
  network: 'Network', allow_private_network: 'Private network', yolo: 'YOLO flag',
}
const conflicts = computed(() => props.cfg.permissions?.filter(p => p.requested).length || 0)
const selected = ref('')
const local = ref(false)
const form = ref(null)
const baseline = ref(null)
const assignments = ref(null)
const workers = ref(null)
const limits = ref(null)
const defaultsOpen = ref(false)
const creating = ref(false)
const template = ref(null)
const permissions = computed(() => Object.fromEntries(props.cfg.permissions.map(p => [p.name, p.value])))
const newName = ref('')
const createError = ref('')
const hasOverride = name => props.cfg.workspace_overrides.includes(name)
const original = computed(() => props.cfg.profile_originals?.[selected.value])
const isGlobal = computed(() => globals.value.includes(selected.value))
const canDelete = computed(() => local.value
  ? hasOverride(selected.value) && (isGlobal.value || selected.value !== active.value)
  : isGlobal.value && selected.value !== props.cfg.default_profile && !(store.workspace && selected.value === active.value && !original.value))
const source = computed(() => (!local.value && original.value) || props.cfg.profiles[selected.value])
const editingOriginal = computed(() => !local.value && !!original.value)
const activeVersion = computed(() => selected.value === active.value && !editingOriginal.value)
const changed = computed(() => {
  if (!form.value) return []
  const after = profilePayload(form.value)
  const labels = { agent: 'Chat', master: 'Coordinator', team_instructions: 'Workflow', workers: 'Workers', limits: 'Limits', timeouts: 'Timeouts' }
  return Object.keys(labels).filter(k => JSON.stringify(after[k]) !== JSON.stringify(baseline.value[k])).map(k => labels[k])
})
const dirty = computed(() => creating.value ? !!newName.value.trim() : changed.value.length > 0)
const scopeHint = computed(() => {
  if (!store.workspace) return 'Shared by projects using this profile.'
  if (!local.value) return original.value
    ? 'Editing the global version. This project will keep its own settings.'
    : 'Changes apply to all projects that inherit this profile.'
  return hasOverride(selected.value) ? 'This project has its own copy. Global changes won’t affect it.'
    : 'Uses the global profile. Saving here creates a project copy.'
})
const externalProviders = computed(() => {
  const p = form.value
  if (!p) return []
  const refs = [p.agent.model, p.master.model, ...p.workers.flatMap(w => [w.model, w.retry_model])]
  return [...new Set(refs.filter(Boolean).map(m => m.split('/')[0]))].filter(name => {
    const url = props.cfg.providers[name]?.base_url || ''
    return !/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::|\/|$)/i.test(url)
  })
})
const currentChat = computed(() => {
  const session = store.state?.session
  if (!activeVersion.value || session?.mode !== 'build' || !session.model) return ''
  const model = modelInfo.value[session.model]
  if (session.model === form.value.agent.model && (!model?.effort || session.effort === form.value.agent.effort)) return ''
  return session.model + (model?.effort && session.effort ? ` · ${effortLabel(model, session.effort)}` : '')
})

function reset() {
  error('')
  if (!source.value) { form.value = null; return }
  const p = JSON.parse(JSON.stringify(source.value))
  p.workers ||= []
  p.timeouts ||= {}
  for (const w of p.workers) {
    w.instances ||= 1
    w.effort ||= 'medium'
    w.retry_model ||= ''
    w.retry_effort ||= ''
    if (!w.complexity?.length) w.complexity = [1, 2, 3, 4, 5]
  }
  baseline.value = profilePayload(p)
  form.value = p
}
function load(name, project = !!store.workspace) {
  selected.value = name
  local.value = project
  reset()
}
load(names.value.includes(active.value) ? active.value : names.value[0] || '')
async function reveal({ name, project, field, worker }) {
  load(name, project)
  await nextTick()
  if (worker) workers.value.reveal(worker, field)
  else assignments.value.querySelector(`.${field} + .app-select button`)?.focus()
}
function showLimits() {
  limits.value.open = true
  limits.value.querySelector('input').focus()
}
async function select(name) {
  if (name !== selected.value && await canLeave()) {
    load(name)
    assignments.value?.scrollIntoView({ block: 'nearest' })
  }
}
async function chooseScope(project) {
  if (project === local.value) return
  if (original.value && !await canLeave()) return
  local.value = project
  if (original.value) reset()
}
async function activate() {
  const name = selected.value
  const agent = props.cfg.profiles[name].agent
  const model = modelInfo.value[agent.model]
  const target = agent.model + (model?.effort ? ` · ${effortLabel(model, agent.effort)}` : '')
  if (!await ask(`Use “${name}” in this project?`, `This replaces “${active.value}” and sets the current session’s Chat model to ${target}. The global default stays the same.`, 'Use profile', 'Cancel', false)) return
  busy.value = true
  try { if (await switchProfile(name)) load(name) }
  finally { busy.value = false }
}
function startAdd() {
  template.value = null
  newName.value = ''
  createError.value = ''
  creating.value = true
}
function chooseTemplate(item) {
  if (!newName.value || newName.value === template.value?.name) newName.value = item?.name || ''
  template.value = item
  createError.value = ''
}
async function create() {
  const name = newName.value.trim()
  if (!name) return
  if (names.value.includes(name)) { createError.value = 'This profile name is already in use.'; return }
  if (!models.value.length) { createError.value = 'Add a model in Models first.'; return }
  const base = source.value || {
    agent: { model: models.value[0], effort: 'medium' }, master: { model: '', effort: 'high' },
    workers: [], limits: { max_parallel: 8, max_iterations: 6 },
  }
  await update(() => api.saveProfile(name, workflowProfile(base, template.value)), 'Profile created', () => {
    creating.value = false
    load(name, false)
  }, message => { createError.value = message })
}
function setDefault(name) {
  return update(() => api.setDefaultProfile(name), 'Global default profile: ' + name)
}
async function remove() {
  if (!canDelete.value || busy.value) return
  const name = selected.value
  const id = local.value ? store.workspace.id : ''
  const detail = id ? (isGlobal.value ? 'This project will use the shared version again.' : 'This profile exists only in this project.')
    : 'Projects that use this shared profile will need another profile. Local copies are kept.'
  if (!await ask(`${id ? 'Remove project override for' : 'Delete global profile'} “${name}”?`, detail, id ? 'Remove override' : 'Delete profile')) return
  await update(() => api.deleteProfile(name, id), id ? 'Project override removed' : 'Profile deleted',
    () => load(names.value.includes(name) ? name : names.value.includes(active.value) ? active.value : props.cfg.default_profile))
}

const invalid = computed(() => {
  const p = form.value
  if (!p) return ''
  if (!models.value.includes(p.agent.model)) return 'Choose a configured chat model.'
  if (p.master.model && !models.value.includes(p.master.model)) return 'Choose a configured coordinator model.'
  const positive = n => Number.isInteger(n) && n > 0
  const badSteps = n => n != null && n !== '' && !positive(n)
  if (!positive(p.limits.max_parallel) || !positive(p.limits.max_iterations)) return 'Parallel and iteration limits must be positive whole numbers.'
  if (badSteps(p.agent.max_steps) || badSteps(p.master.max_steps)) return 'Max steps must be a positive whole number or blank.'
  for (const [label, value] of [['First token', p.timeouts.first_token], ['Stream idle', p.timeouts.idle]]) {
    if (value?.trim() && !validDuration(value.trim())) return `${label} timeout needs a duration such as 180s.`
  }
  const ids = new Set()
  for (const w of p.workers) {
    if (!w.id || ids.has(w.id)) return `Choose a unique role for ${w.id || 'each worker'}.`
    ids.add(w.id)
    if (['reviewer', 'verifier'].includes(w.id) && workerAccess(w, {}) === 'Edit') return `${w.id}: select read-only tools for final review.`
    if (!models.value.includes(w.model) || (w.retry_model && !models.value.includes(w.retry_model))) return `${w.id}: select configured models for both attempts.`
    if (!positive(w.instances) || badSteps(w.max_steps)) return `${w.id}: instances and max steps must be positive whole numbers.`
  }
  return ''
})
function save() {
  if (busy.value || !dirty.value || invalid.value) return
  const name = selected.value
  const workspace = local.value ? store.workspace.id : ''
  const payload = profilePayload(form.value)
  return update(() => api.saveProfile(name, payload, workspace), 'Profile saved', reset)
}
watch(dirty, () => error(''))
defineExpose({ dirty, reveal, addLabel: 'New profile', addDisabled: dirty, startAdd })
</script>

<template>
  <div class="config-grid profiles-grid">
    <aside class="profile-side">
      <div class="profile-section">
        <div class="settings-list-head">Saved profiles <span class="count-pill">{{ names.length }}</span></div>
        <button v-for="name in names" :key="name" :aria-pressed="selected === name"
          :class="['profile-item', { active: selected === name }]" @click="select(name)">
          <span class="profile-item-head">
            <span class="provider-name">{{ name }}</span>
            <span v-if="name === cfg.default_profile" class="mini-badge">Default</span>
            <span v-if="store.workspace && name === active" class="mini-badge accent">Active</span>
          </span>
          <small :title="cfg.profiles[name].workers.map(w => w.id).join(', ')">{{ cfg.profiles[name].workers.length }} roles · {{ cfg.profiles[name].workers.map(w => w.id).join(', ') }}</small>
        </button>
      </div>
      <div class="profile-mobile">
        <AppSelect :model-value="selected" :options="names" aria-label="Profile to edit" @change="select"/>
        <button class="btn" :aria-expanded="defaultsOpen" @click="defaultsOpen = !defaultsOpen">Defaults <ChevronDown/></button>
      </div>
      <div :class="['profile-defaults', { expanded: defaultsOpen }]">
        <div class="field">
          <span>Global default profile</span>
          <AppSelect :model-value="cfg.default_profile" :options="globals" :disabled="dirty" aria-label="Global default profile" @change="setDefault"/>
          <small>Applies immediately to projects without a selected profile.</small>
        </div>
      </div>
    </aside>
    <div v-if="form" class="config-editor">
      <section ref="assignments" class="editor-card profile-chain-card" aria-label="Chat and Team defaults">
        <div class="editor-head profile-heading">
          <div class="profile-item-head">
            <h3>{{ selected }}</h3>
            <span v-if="activeVersion" class="mini-badge accent">{{ store.workspace ? 'Active' : 'Default' }}</span>
            <button v-else-if="store.workspace && !editingOriginal" class="btn small" :disabled="dirty || store.busy || store.board.queue?.running" @click="activate">Use in this project</button>
            <span v-if="local && hasOverride(selected)" class="mini-badge">Project override</span>
          </div>
          <div v-if="store.workspace" class="profile-scope-row" role="group" aria-label="Profile version to edit">
            <button :aria-pressed="local" @click="chooseScope(true)">For this project</button>
            <button :aria-pressed="!local" :disabled="!isGlobal" @click="chooseScope(false)">Global profile</button>
          </div>
        </div>
        <p class="config-note">{{ scopeHint }}</p>
        <div class="assignment-grid">
          <div class="assignment-row column-labels" aria-hidden="true"><span>Role</span><span>Model</span><span>Effort</span></div>
          <div v-for="[key, title, icon] in [['agent','Chat', MessageSquare], ['master','Coordinator', Users]]" :key="key" class="assignment-row">
            <span :class="key"><component :is="icon"/>{{ title }}</span>
            <AppSelect v-model="form[key].model" :options="key === 'agent' ? models : [{ value: '', label: 'Same as chat model' }, ...models]"
              :aria-label="key === 'agent' ? 'Default chat model' : 'Team coordinator model'" />
            <ConfigEffort v-model="form[key].effort" :model="modelInfo[form[key].model || form.agent.model]" :label="key === 'agent' ? 'Agent effort' : 'Coordinator effort'"/>
          </div>
        </div>
        <p v-if="externalProviders.length" class="external-notice"><Globe/><span>Code and context may be sent to <b>{{ externalProviders.join(', ') }}</b>.</span></p>
        <p v-if="currentChat" class="config-note">The current chat keeps {{ currentChat }}. Switch models in Chat to change it.</p>
      </section>
      <ConfigWorkers ref="workers" :key="selected + local" :profile="form" :models="models" :model-info="modelInfo" :providers="cfg.providers" :permissions="permissions" @limits="showLimits" />
      <details ref="limits" class="editor-card advanced-settings">
        <summary><SlidersHorizontal/>Limits and timeouts <span>{{ form.limits.max_parallel }} parallel · {{ form.limits.max_iterations }} iterations</span></summary>
        <div class="form-row">
          <label class="field"><span>Max parallel</span><input v-model.number="form.limits.max_parallel" type="number" min="1" /></label>
          <label class="field"><span>Max iterations</span><input v-model.number="form.limits.max_iterations" type="number" min="1" /></label>
          <label class="field"><span>Agent max steps</span><input v-model.number="form.agent.max_steps" type="number" min="1" placeholder="Default" /></label>
          <label class="field"><span>Coordinator max steps</span><input v-model.number="form.master.max_steps" type="number" min="1" placeholder="Default" /></label>
          <label class="field"><span>First token timeout</span><input v-model="form.timeouts.first_token" placeholder="180s" /></label>
          <label class="field"><span>Stream idle timeout</span><input v-model="form.timeouts.idle" placeholder="180s" /></label>
        </div>
      </details>
      <details v-if="cfg.permissions?.length" class="editor-card policy-panel" :open="conflicts > 0">
        <summary><ShieldCheck/>Effective permissions
          <span v-if="conflicts">{{ conflicts }} workspace {{ conflicts === 1 ? 'override' : 'overrides' }} blocked</span>
        </summary>
        <p>These permissions apply across profiles. They control individual tools. Project code runs with your system access.</p>
        <dl>
          <div v-for="p in cfg.permissions" :key="p.name" :data-permission="p.name">
            <dt>{{ permissionNames[p.name] || p.name }}</dt>
            <dd>{{ p.value }} · {{ p.source }}</dd>
            <dd v-if="p.requested" class="policy-conflict">Workspace requested {{ p.requested }}. The {{ p.source }} limit takes precedence.</dd>
          </div>
        </dl>
        <p v-if="cfg.permissions.some(p => p.value === 'ask')">Interactive approval is unavailable. Use deny to block a tool.</p>
      </details>
      <div v-if="canDelete" class="editor-actions profile-delete">
        <button class="btn ghost danger" :disabled="dirty" @click="remove">{{ local ? 'Remove override' : 'Delete profile' }}</button>
      </div>
      <div v-if="changed.length" class="save-profile">
        <span class="dirty-pill" :role="invalid ? 'alert' : 'status'">{{ invalid || `Unsaved · ${selected} · ${changed.join(', ')}` }}</span>
        <button class="btn ghost" @click="reset">Discard</button>
        <button class="btn primary" :disabled="busy || !!invalid" @click="save">{{ busy ? 'Saving…' : local ? 'Save for this project' : store.workspace ? 'Save globally' : 'Save profile' }}</button>
      </div>
    </div>
    <div v-else class="config-empty"><h3>No saved profiles</h3><p>Create a profile to assign models and workers.</p></div>
    <AppDialog :open="creating" panel-class="settings-confirm workflow-dialog" title-id="new-profile-title" initial-focus="input" :close-on-backdrop="!newName" @close="!busy && (creating = false)">
      <h3 id="new-profile-title">New global profile</h3>
      <p v-if="selected">Use model assignments from <b>{{ selected }}</b>{{ local && hasOverride(selected) ? ' in this project' : '' }}. Creating a profile keeps your active and default profiles unchanged.</p>
      <div class="workflow-choices" role="group" aria-label="Team workflow">
        <button :disabled="busy" :aria-pressed="!template" @click="chooseTemplate(null)">{{ selected ? 'Copy profile' : 'Basic profile' }}</button>
        <button v-for="item in workflows" :key="item.name" :disabled="busy" :aria-pressed="template?.name === item.name" @click="chooseTemplate(item)">{{ item.name }}</button>
      </div>
      <div v-if="template" class="workflow-preview">
        <b>{{ template.roles.join(' · ') }}</b>
        <p>{{ template.instructions }}</p>
        <small>Uses the workflow’s tool permissions. Review them before activation. Chat keeps its own Plan / Act mode.</small>
      </div>
      <p v-else-if="selected">Copies all saved roles, tool permissions, limits and Team instructions.</p>
      <label class="field new-profile"><span>Profile name</span><input v-model="newName" :disabled="busy" placeholder="Profile name" @keyup.enter="create"/></label>
      <p v-if="createError" class="error-text" role="alert">{{ createError }}</p>
      <div class="editor-actions">
        <button class="btn ghost" :disabled="busy" @click="creating = false">Cancel</button>
        <button class="btn primary" :disabled="busy || !newName.trim()" @click="create">Create profile</button>
      </div>
    </AppDialog>
  </div>
</template>
