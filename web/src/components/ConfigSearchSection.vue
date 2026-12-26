<script setup>
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { toast } from '../store'

const props = defineProps({
  cfg: { type: Object, default: null },
  reload: { type: Function, required: true },
})
const emit = defineEmits(['error'])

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
let keyTimer = null

function syncSearchConfig(config) {
  const search = config?.search || {}
  Object.assign(searchForm, {
    provider: search.provider || 'tavily',
    max_results: search.max_results || 5,
    base_url: search.base_url || '',
    api_key: '',
  })
}
watch(() => props.cfg, config => { syncSearchConfig(config); searchKeyArmed.value = false }, { immediate: true })

const searchDirty = computed(() => {
  const saved = props.cfg?.search || {}
  return searchForm.provider !== (saved.provider || 'tavily') ||
    Number(searchForm.max_results) !== (saved.max_results || 5) ||
    (searchForm.provider === 'searxng' && searchForm.base_url.trim() !== (saved.base_url || '')) ||
    !!searchForm.api_key.trim()
})

async function saveSearchConfig() {
  if (savingSearch.value) return
  emit('error', '')
  const maxResults = Number(searchForm.max_results)
  const baseURL = searchForm.base_url.trim()
  if (!Number.isInteger(maxResults) || maxResults < 1 || maxResults > 20) {
    emit('error', 'Max results must be a whole number between 1 and 20.')
    return
  }
  if (searchForm.provider === 'searxng' && !/^https?:\/\/\S+$/i.test(baseURL)) {
    emit('error', 'Enter an HTTP(S) base URL for SearXNG.')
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
    await props.reload()
    await nextTick()
    syncSearchConfig(props.cfg)
    toast('Search settings saved')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingSearch.value = false }
}
async function clearSearchKey() {
  if (savingSearch.value || !props.cfg?.search?.has_key) return
  if (!searchKeyArmed.value) {
    searchKeyArmed.value = true
    clearTimeout(keyTimer)
    keyTimer = setTimeout(() => { searchKeyArmed.value = false }, 4000)
    return
  }
  searchKeyArmed.value = false
  clearTimeout(keyTimer)
  savingSearch.value = true
  emit('error', '')
  try {
    await api.clearSearchKey()
    await props.reload()
    await nextTick()
    syncSearchConfig(props.cfg)
    toast('Search API key removed')
  } catch (e) { emit('error', e.message); toast(e.message, 'error') }
  finally { savingSearch.value = false }
}
onBeforeUnmount(() => clearTimeout(keyTimer))
</script>

<template>
  <div class="config-grid">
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
          <input v-model="searchForm.api_key" autocomplete="new-password" type="password" :placeholder="cfg?.search?.has_key ? 'Leave blank to keep the saved key' : 'API key'"/>
          <small v-if="cfg?.search?.has_key">Saved key: {{ cfg.search.masked_key }}</small>
          <small v-else>Required for this provider. Keys are stored only in the global config.</small>
        </label>
        <label v-else class="field"><span>Base URL (SearXNG)</span><input v-model="searchForm.base_url" placeholder="http://127.0.0.1:8080" /><small>SearXNG does not need an API key.</small></label>
        <label class="field short"><span>Max results</span><input v-model.number="searchForm.max_results" type="number" min="1" max="20" /></label>
        <p class="config-note">Agents use this provider for the native web search tool.</p>
        <div class="editor-actions">
          <button class="btn primary" :disabled="savingSearch || !searchDirty" @click="saveSearchConfig">{{ savingSearch ? 'Saving…' : 'Save search settings' }}</button>
          <button v-if="cfg?.search?.has_key" class="btn small ghost danger" :disabled="savingSearch" @click="clearSearchKey">{{ searchKeyArmed ? 'Confirm removal' : 'Remove API key' }}</button>
        </div>
      </div>
    </div>
  </div>
</template>
