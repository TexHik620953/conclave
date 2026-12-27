<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronDown, Plus, Trash2 } from '@lucide/vue'
import { effortLabel, workerCapacity } from '../configForm'
import { roles, roleDefaults, toolSetName, toolSets, workerAccess } from '../workflows'
import AppSelect from './AppSelect.vue'
import ConfigEffort from './ConfigEffort.vue'

const props = defineProps({ profile: Object, models: Array, modelInfo: Object, providers: Object, permissions: Object })
defineEmits(['limits'])
const roleNames = Object.keys(roles)
const levels = [1, 2, 3, 4, 5]
const expanded = ref(-1)
const list = ref(null)
const workers = computed(() => props.profile.workers)
const capacity = computed(() => workerCapacity(props.profile, props.providers))
const retryModels = computed(() => [{ value: '', label: 'Same as model' }, ...props.models])
watch(() => props.profile, (profile, previous) => {
  const role = previous.workers[expanded.value]?.id
  expanded.value = profile.workers.findIndex(w => w.id === role)
})

function choices(id) {
  const taken = new Set(workers.value.map(w => w.id))
  return [id, ...roleNames.filter(role => !taken.has(role))]
}
function setRole(w, id) {
  if (!w.responsibility || w.responsibility === roles[w.id]?.[1]) w.responsibility = roleDefaults(id).responsibility
  w.id = id
}
function toolOptions(w) {
  const current = toolSetName(w)
  const options = [
    { value: 'inspect', label: 'Inspect files' },
    { value: 'verify', label: 'Inspect + run checks' },
    { value: 'edit', label: 'Edit files' },
    { value: 'develop', label: 'Edit files + shell' },
  ]
  if (current === 'custom' || current === 'default') {
    options.unshift({ value: current, label: current === 'custom' ? 'Custom tools' : 'Default tools' })
  }
  return options
}
function complexity(values) {
  const sorted = [...values].sort()
  const first = sorted[0], last = sorted.at(-1)
  return last - first === sorted.length - 1 && first !== last ? `C${first}–${last}` : `C${sorted.join(', ')}`
}
function sameRetry(w) {
  return (!w.retry_model || w.retry_model === w.model) && (!w.retry_effort || w.retry_effort === w.effort || !props.modelInfo[w.model]?.effort)
}
function details(model, effort) {
  const provider = model.split('/')[0]
  const info = props.modelInfo[model]
  return info?.effort ? `${provider} · ${effortLabel(info, effort)}` : provider
}
async function reveal(worker, field) {
  expanded.value = workers.value.findIndex(w => w.id === worker)
  await nextTick()
  const control = list.value?.querySelector(`.worker-row .${field} button`)
  control?.scrollIntoView({ block: 'center' })
  control?.focus()
}
function toggleLevel(w, n) {
  if (!w.complexity.includes(n)) w.complexity = [...w.complexity, n].sort()
  else if (w.complexity.length > 1) w.complexity = w.complexity.filter(c => c !== n)
}
async function addWorker() {
  const used = new Set(workers.value.map(w => w.id))
  let n = 1
  while (used.has(`worker-${n}`)) n++
  const id = roleNames.find(role => !used.has(role)) || `worker-${n}`
  workers.value.push({
    ...roleDefaults(id), model: props.profile.agent.model, effort: 'medium', retry_model: '', retry_effort: '',
    instances: 1, complexity: [1, 2, 3, 4, 5],
  })
  expanded.value = workers.value.length - 1
  await nextTick()
  list.value?.querySelector('.worker-row button')?.focus()
}
function removeWorker(i) {
  workers.value.splice(i, 1)
  expanded.value = -1
  nextTick(() => list.value?.querySelectorAll('.worker-route')[Math.min(i, workers.value.length - 1)]?.focus())
}
defineExpose({ reveal })
</script>

<template>
  <section class="editor-card workers-card">
    <div class="editor-head">
      <div>
        <h3>Workers <span class="count-pill">{{ workers.length }}</span></h3>
        <p>Up to {{ capacity.concurrent }} concurrent workers · {{ capacity.total }} slots · <button class="link-btn" @click="$emit('limits')">Profile limit: {{ capacity.limit }}</button></p>
        <p v-if="capacity.capped.length" class="chain-external">Provider limits: {{ capacity.capped.join(', ') }}</p>
      </div>
      <button class="btn small" :disabled="!models.length" @click="addWorker"><Plus/>Add worker</button>
    </div>
    <label class="field workflow-field"><span>Team instructions</span>
      <textarea v-model="profile.team_instructions" rows="2" placeholder="How should the coordinator plan and sequence work?"/>
    </label>
    <div v-if="workers.length" ref="list" class="worker-list">
      <div class="worker-columns column-labels" aria-hidden="true"><span>Role / slots</span><span>First attempt</span><span>Retry</span></div>
      <div v-for="(w, i) in workers" :key="i" class="worker-entry">
        <button class="worker-route worker-columns" :aria-expanded="expanded === i" :aria-label="`Edit worker ${w.id}`"
          @click="expanded = expanded === i ? -1 : i">
          <span class="worker-title"><b>{{ w.id }}</b><small>{{ workerAccess(w, permissions) }} · {{ complexity(w.complexity) }} · {{ w.instances }} {{ w.instances === 1 ? 'slot' : 'slots' }}</small></span>
          <span :title="w.model"><i>First attempt</i>{{ w.model.split('/').slice(1).join('/') }}<small>{{ details(w.model, w.effort) }}</small></span>
          <span v-if="sameRetry(w)" class="same-retry"><i>Retry</i>Same as first attempt</span>
          <span v-else :title="w.retry_model || w.model"><i>Retry</i>{{ (w.retry_model || w.model).split('/').slice(1).join('/') }}<small>{{ details(w.retry_model || w.model, w.retry_effort || w.effort) }}</small></span>
          <ChevronDown/>
        </button>
        <div v-if="expanded === i" class="worker-row">
          <div class="field"><span>Worker role</span><AppSelect :model-value="w.id" :options="choices(w.id)" :disabled="w.id === 'researcher'" aria-label="Worker role" @change="setRole(w, $event)"/></div>
          <button v-if="w.id !== 'researcher'" class="btn small ghost danger" :aria-label="`Remove worker ${w.id}`" @click="removeWorker(i)"><Trash2/>Remove</button>
          <span v-else class="config-note">Built-in role</span>
          <label class="field full workflow-field"><span>Responsibility</span>
            <textarea v-model="w.responsibility" rows="2" placeholder="What should this worker focus on?"/>
          </label>
          <div class="field"><span>Worker tools</span>
            <AppSelect :model-value="toolSetName(w)" :options="toolOptions(w)" aria-label="Worker tools" @change="toolSets[$event] && (w.tools = [...toolSets[$event]])"/>
          </div>
          <div class="field"><span>Effective access</span><b class="worker-access">{{ workerAccess(w, permissions) }}</b></div>
          <p class="config-note">Changing the role keeps its tools. {{ workerAccess(w, permissions) === 'Verify' ? 'Checks require a configured or detected command.' : 'Project permissions apply.' }}</p>
          <div class="field model"><span>Model</span><AppSelect v-model="w.model" :options="models" aria-label="Worker model"/></div>
          <div class="field"><span>Effort</span><ConfigEffort v-model="w.effort" :model="modelInfo[w.model]" label="Worker effort"/></div>
          <div class="field retry_model"><span>Retry model</span><AppSelect v-model="w.retry_model" :options="retryModels" aria-label="Retry model"/></div>
          <div class="field"><span>Retry effort</span><ConfigEffort v-model="w.retry_effort" :model="modelInfo[w.retry_model || w.model]" label="Retry effort" retry/></div>
          <p v-if="!modelInfo[w.model]?.tools || (w.retry_model && !modelInfo[w.retry_model]?.tools)" class="config-note chain-external">Both models need tool support before this worker can run.</p>
          <div class="worker-limits">
            <div class="field"><span>Task complexity</span>
              <div class="level-picker" role="group" aria-label="Allowed complexity">
                <button v-for="n in levels" :key="n" :aria-pressed="w.complexity.includes(n)" :disabled="w.complexity.length === 1 && w.complexity[0] === n" @click="toggleLevel(w, n)">C{{ n }}</button>
              </div>
            </div>
            <label class="field"><span>Instances</span><input v-model.number="w.instances" type="number" min="1"/></label>
            <label class="field"><span>Max steps</span><input v-model.number="w.max_steps" type="number" min="1" placeholder="Default"/></label>
          </div>
          <p class="config-note">Configured tools: {{ w.tools?.join(', ') || 'Default worker tools, including file writes when allowed' }}.</p>
        </div>
      </div>
    </div>
    <p v-else class="config-note">Add a worker to assign Team tasks.</p>
  </section>
</template>
