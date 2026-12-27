<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue'
import { Cable, CircleCheck, Cpu, Globe, Plus, Server, Users, X } from '@lucide/vue'
import { api } from '../api'
import { store, toast, refreshState } from '../store'
import ConfigProfilesSection from './ConfigProfilesSection.vue'
import ConfigProvidersSection from './ConfigProvidersSection.vue'
import ConfigMCPSection from './ConfigMCPSection.vue'
import ConfigSearchSection from './ConfigSearchSection.vue'
import ConfigServerSection from './ConfigServerSection.vue'
import AppDialog from './AppDialog.vue'
import '../settings.css'

const cfg = ref(null)
const loading = ref(true)
const configError = ref('')
const saved = ref('')
const busy = ref(false)
const body = ref(null)
const editor = ref(null)
const tab = computed(() => store.configTab)
const sections = [
  ['profiles', 'Profiles', Users, 'Choose the default Chat model and how Team assigns work.', ConfigProfilesSection],
  ['providers', 'Models', Cpu, 'Connect a provider, then add models to use in Chat and Team.', ConfigProvidersSection],
  ['mcp', 'MCP servers', Cable, 'Connect tools through a local process or an HTTP endpoint.', ConfigMCPSection],
  ['search', 'Web search', Globe, 'Agents use one search provider across all projects.', ConfigSearchSection],
  ['server', 'Server', Server, 'Manage access to the Conclave web interface and API.', ConfigServerSection],
]
const section = computed(() => sections.find(([id]) => id === tab.value))
const question = ref(null)
function ask(title, detail, action, cancel = 'Cancel', danger = true) {
  if (question.value) return false
  return new Promise(resolve => { question.value = { title, detail, action, cancel, danger, resolve } })
}
function answer(yes) {
  question.value?.resolve(yes)
  question.value = null
}
function canLeave() {
  if (busy.value || question.value) return false
  return !editor.value?.dirty || ask('Discard unsaved changes?', `Your edits in ${section.value[1]} will be lost.`, 'Discard changes', 'Keep editing')
}
function error(message) { configError.value = message }
provide('settings', { ask, canLeave, update, busy, error, openAssignment, refresh })
defineExpose({ canLeave })
async function switchTab(id) {
  if (tab.value !== id && await canLeave()) store.configTab = id
}
async function openAssignment(assignment) {
  await switchTab('profiles')
  await nextTick()
  editor.value?.reveal?.(assignment)
}
function warnBeforeClose(e) {
  e.preventDefault()
  e.returnValue = true
}
watch(() => editor.value?.dirty || busy.value, active => {
  if (active) window.addEventListener('beforeunload', warnBeforeClose)
  else window.removeEventListener('beforeunload', warnBeforeClose)
})
onBeforeUnmount(() => {
  answer(false)
  window.removeEventListener('beforeunload', warnBeforeClose)
})
watch(tab, () => {
  saved.value = ''
  configError.value = ''
  body.value?.scrollTo(0, 0)
})
watch(() => editor.value?.dirty, dirty => { if (dirty) saved.value = '' })
onMounted(load)
async function loadConfig() {
  cfg.value = await api.config(store.workspace?.id)
}
async function load() {
  loading.value = true
  configError.value = ''
  try {
    await loadConfig()
  } catch (e) { configError.value = e.message }
  finally { loading.value = false }
}
async function refresh() {
  await loadConfig()
  if (store.workspace) refreshState().catch(e => toast(e.message, 'error'))
}
// Every editor waits for the saved config before resetting its draft. A failed
// refresh must not look like a failed write (especially after a deletion).
async function update(action, message, done, failed = error) {
  if (busy.value) return
  busy.value = true
  saved.value = ''
  error('')
  try {
    const result = await action()
    try { await refresh() }
    catch (e) {
      cfg.value = null
      error(`${message}. Could not reload settings: ${e.message}`)
      return
    }
    await nextTick()
    done?.()
    if (!result?.warnings?.length) saved.value = message
  } catch (e) { failed(e.message) }
  finally { busy.value = false }
}
</script>

<template>
  <section class="config-shell">
    <div class="config-top">
      <nav class="config-tabs" aria-label="Settings sections">
        <button v-for="[id, label, icon] in sections" :key="id" :aria-label="label" :aria-current="tab === id ? 'page' : undefined" :class="{ active: tab === id }" :disabled="busy" @click="switchTab(id)">
          <component :is="icon"/>
          <span v-if="id === 'mcp'">MCP<span class="settings-suffix"> servers</span></span>
          <span v-else-if="id === 'search'">Web<span class="settings-suffix"> search</span></span>
          <span v-else>{{ label }}</span>
        </button>
        <span v-if="busy || saved" class="settings-feedback" role="status" :title="saved">
          <CircleCheck v-if="!busy"/><span>{{ busy ? 'Saving settings…' : saved }}</span>
        </span>
      </nav>
    </div>

    <div ref="body" class="config-body" :inert="busy" @input="error('')">
      <header class="settings-head">
        <div>
          <div class="settings-title"><h2>{{ tab === 'providers' ? 'Providers & models' : section[1] }}</h2>
            <span v-if="!store.workspace || tab !== 'profiles'" class="mini-badge" title="Shared by every project">Global</span>
          </div>
          <p>{{ section[3] }}</p>
        </div>
        <button v-if="editor?.addLabel" class="btn primary" :disabled="editor.addDisabled" :title="editor.addDisabled ? 'Save or discard your edits first' : undefined" @click="editor.startAdd()"><Plus/>{{ editor.addLabel }}</button>
      </header>
      <div v-if="configError" class="config-error" role="alert"><span>{{ configError }}</span><button class="icon-btn" aria-label="Dismiss error" @click="configError = ''"><X/></button></div>
      <div v-if="loading" class="muted" role="status">Loading settings…</div>
      <button v-else-if="!cfg" class="btn" @click="load">Retry</button>
      <component v-else :is="section[4]" ref="editor" :cfg="cfg" />
    </div>
    <AppDialog :open="!!question" panel-class="settings-confirm" title-id="settings-question" initial-focus=".cancel" @close="answer(false)">
      <template v-if="question">
        <h3 id="settings-question">{{ question.title }}</h3>
        <p>{{ question.detail }}</p>
        <div class="editor-actions">
          <button class="btn cancel" @click="answer(false)">{{ question.cancel }}</button>
          <button :class="['btn', question.danger ? 'danger' : 'primary']" @click="answer(true)">{{ question.action }}</button>
        </div>
      </template>
    </AppDialog>
  </section>
</template>
