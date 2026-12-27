<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { Cable, Cpu, Globe, Plus, Server, Users, X } from '@lucide/vue'
import { api } from '../api'
import { store, toast, refreshState } from '../store'
import ConfigProfilesSection from './ConfigProfilesSection.vue'
import ConfigProvidersSection from './ConfigProvidersSection.vue'
import ConfigMCPSection from './ConfigMCPSection.vue'
import ConfigSearchSection from './ConfigSearchSection.vue'
import ConfigServerSection from './ConfigServerSection.vue'

const cfg = ref(null)
const loading = ref(true)
const configError = ref('')
const body = ref(null)
const providersRef = ref(null)
const tab = computed({ get: () => store.configTab, set: value => { store.configTab = value } })
const sections = [
  ['profiles', 'Profiles', Users, 'Assign models to Chat, the Team coordinator and workers.'],
  ['providers', 'Models', Cpu, 'Connect a provider, test the connection and choose which models to use.'],
  ['mcp', 'MCP servers', Cable, 'Connect external tools using a local process or HTTP.'],
  ['search', 'Web search', Globe, 'Choose how agents search the web.'],
  ['server', 'Server', Server, 'Choose where the Conclave web interface listens.'],
]
const section = computed(() => sections.find(([id]) => id === tab.value))
watch(tab, () => {
  configError.value = ''
  body.value?.scrollTo(0, 0)
})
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
</script>

<template>
  <section class="config-shell">
    <div class="config-top">
      <nav class="config-tabs" aria-label="Settings sections">
        <button v-for="[id, label, icon] in sections" :key="id" :aria-label="label" :aria-current="tab === id ? 'page' : undefined" :class="{ active: tab === id }" @click="tab = id">
          <component :is="icon"/>
          <span v-if="id === 'mcp'">MCP<span class="settings-suffix"> servers</span></span>
          <span v-else-if="id === 'search'">Web<span class="settings-suffix"> search</span></span>
          <span v-else>{{ label }}</span>
        </button>
      </nav>
    </div>

    <div ref="body" class="config-body">
      <header class="page-head settings-head">
        <div><h2>{{ tab === 'providers' ? 'Providers & models' : section[1] }}</h2><p>{{ section[3] }}</p></div>
        <button v-if="tab === 'providers' && cfg" class="btn primary" @click="providersRef?.startAdd()"><Plus/> Add provider</button>
      </header>
      <div v-if="configError" class="config-error" role="alert"><span>{{ configError }}</span><button class="icon-btn" aria-label="Dismiss error" @click="configError = ''"><X/></button></div>
      <div v-if="loading" class="muted" role="status">Loading settings…</div>
      <button v-else-if="!cfg" class="btn" @click="load">Retry</button>
      <template v-else>
        <ConfigProfilesSection v-if="tab === 'profiles'" :cfg="cfg" :reload="refresh" @error="message => configError = message"/>
        <ConfigProvidersSection v-if="tab === 'providers'" ref="providersRef" :cfg="cfg" :reload="refresh" @error="message => configError = message"/>
        <ConfigMCPSection v-if="tab === 'mcp'" :cfg="cfg" :reload="refresh" @error="message => configError = message"/>
        <ConfigSearchSection v-if="tab === 'search'" :cfg="cfg" :reload="refresh" @error="message => configError = message"/>
        <ConfigServerSection v-if="tab === 'server'" :cfg="cfg" :reload="refresh" @error="message => configError = message"/>
      </template>
    </div>
  </section>
</template>
