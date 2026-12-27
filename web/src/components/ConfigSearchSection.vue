<script setup>
import { computed, inject, ref } from 'vue'
import { api } from '../api'

const props = defineProps({ cfg: Object })
const { ask, update, error } = inject('settings')
const providers = [
  ['tavily', 'Tavily', 'Web search for AI agents.'],
  ['brave', 'Brave', 'Search the Brave web index.'],
  ['searxng', 'SearXNG', 'Search through your own instance. No API key required.'],
  ['exa', 'Exa', 'Semantic search for web research.'],
]
const saved = computed(() => props.cfg.search)
const savedID = computed(() => saved.value.provider || 'tavily')
const label = id => providers.find(p => p[0] === id)?.[1] || id
const provider = ref(savedID.value)
const key = ref('')
const url = ref(saved.value.base_url)
const max = ref(saved.value.max_results || 5)
const local = computed(() => provider.value === 'searxng')
const switching = computed(() => provider.value !== savedID.value)
const hasKey = computed(() => !switching.value && saved.value.has_key)
const configured = computed(() => savedID.value === 'searxng' ? !!saved.value.base_url : saved.value.has_key)
const dirty = computed(() => switching.value || !!key.value.trim() || max.value !== (saved.value.max_results || 5) ||
  (local.value && url.value.trim() !== saved.value.base_url))
function reset() {
  error('')
  provider.value = savedID.value
  key.value = ''
  url.value = saved.value.base_url
  max.value = saved.value.max_results || 5
}
async function select(id) {
  if (id === provider.value) return
  if (key.value && !await ask('Discard the new key?', `The key entered for ${label(provider.value)} won’t be saved or sent to ${label(id)}.`, 'Discard key', 'Keep editing')) return
  key.value = ''
  provider.value = id
  error('')
}
async function save() {
  if (!dirty.value) return
  if (!Number.isInteger(max.value) || max.value < 1 || max.value > 20) return error('Max results must be a whole number between 1 and 20.')
  if (local.value && !/^https?:\/\/\S+$/i.test(url.value.trim())) return error('Enter an HTTP(S) base URL for SearXNG.')
  if (!local.value && !hasKey.value && !key.value.trim()) return error(`Enter a ${label(provider.value)} API key to enable search.`)
  if (switching.value && saved.value.key_configured &&
    !await ask(`Switch to ${label(provider.value)}?`, `Saving removes the ${label(savedID.value)} key from the global configuration. All projects will use ${label(provider.value)}.`, 'Switch provider')) return
  await update(() => api.saveSearch({
    provider: provider.value, max_results: max.value,
    api_key: local.value ? '' : key.value.trim(), base_url: local.value ? url.value.trim() : '',
  }), 'Search settings saved', reset)
}
async function clearKey() {
  if (await ask(`Remove the ${label(savedID.value)} key?`, 'Web search will be unavailable to agents in all projects until you configure a provider.', 'Remove key')) {
    await update(api.clearSearchKey, 'Search API key removed', reset)
  }
}
defineExpose({ dirty })
</script>

<template>
  <div class="config-grid">
    <aside class="provider-side">
      <div class="settings-list-head">Search providers</div>
      <button v-for="[id, title] in providers" :key="id" :aria-pressed="provider === id"
        :class="['provider-item', { active: provider === id }]" @click="select(id)">
        <span class="provider-name">{{ title }}<span v-if="savedID === id && configured" class="mini-badge accent">Active</span></span>
        <small>{{ id === 'searxng' ? 'Self-hosted' : 'API key' }}</small>
      </button>
    </aside>
    <form class="editor-card" @submit.prevent="save" novalidate>
      <div class="editor-head">
        <div><h3>{{ label(provider) }}</h3><p>{{ providers.find(p => p[0] === provider)?.[2] }}</p></div>
        <span v-if="!configured" class="mini-badge">Search off</span>
      </div>
      <label v-if="!local" class="field"><span>API key</span>
        <input v-model="key" autocomplete="new-password" type="password" :placeholder="hasKey ? 'Leave blank to keep the saved key' : `${label(provider)} API key`"/>
        <small v-if="hasKey">Saved key: {{ saved.masked_key }}</small>
        <small v-else>Required to enable search. Stored only in your global configuration.</small>
      </label>
      <label v-else class="field"><span>Base URL (SearXNG)</span><input v-model="url" placeholder="http://127.0.0.1:8080" /></label>
      <label class="field"><span>Max results</span><input v-model.number="max" class="short-input" type="number" min="1" max="20"/><small>Return 1–20 results per search.</small></label>
      <p v-if="switching" class="config-note" :class="{ 'chain-external': saved.key_configured }">
        {{ saved.key_configured ? `Saving removes the ${label(savedID)} key and switches all projects to ${label(provider)}.`
          : `Saving switches all projects to ${label(provider)}.` }}
      </p>
      <div class="editor-actions save-actions">
        <button class="btn primary" :disabled="!dirty">Save search settings</button>
        <button v-if="dirty" class="btn ghost" type="button" @click="reset">Discard</button>
        <button v-if="!dirty && saved.key_configured" class="btn small ghost danger" type="button" @click="clearKey">Remove API key</button>
      </div>
    </form>
  </div>
</template>
