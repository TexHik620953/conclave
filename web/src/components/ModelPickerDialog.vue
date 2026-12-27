<script setup>
import { computed, nextTick, ref } from 'vue'
import { Check, Cpu, Search, Settings2, X } from '@lucide/vue'
import { store, switchModel } from '../store'

const props = defineProps({
  currentModel: { type: String, default: '' },
})
const dialog = ref(null)
const searchEl = ref(null)
const search = ref('')

const filteredModels = computed(() => {
  const q = search.value.toLowerCase().trim()
  return store.models.filter(m => m.toLowerCase().includes(q))
})
const groupedModels = computed(() => {
  const groups = new Map()
  for (const ref of filteredModels.value) {
    const provider = ref.split('/')[0] || ''
    if (!groups.has(provider)) groups.set(provider, [])
    groups.get(provider).push({
      ref,
      provider,
      name: ref.includes('/') ? ref.slice(ref.indexOf('/') + 1) : ref,
    })
  }
  return [...groups.entries()].map(([provider, items]) => ({ provider, items }))
})

function open() {
  search.value = ''
  dialog.value?.showModal()
  nextTick(() => searchEl.value?.focus())
}
function close() { dialog.value?.close() }
async function choose(model) {
  dialog.value?.close()
  await switchModel(model)
}
function manageProviders() {
  dialog.value?.close()
  store.configTab = 'providers'
  store.view = 'config'
}
defineExpose({ open, close })
</script>

<template>
  <dialog ref="dialog" aria-label="Chat model" class="history-dialog model-dialog" @click.self="close" @keydown.esc.prevent="close" @cancel.prevent="close">
    <div>
      <header class="dialog-head">
        <span class="dialog-icon"><Cpu/></span>
        <div class="dialog-heading">
          <h2>Chat model</h2>
          <p>Choose the model for this conversation.</p>
        </div>
        <button class="icon-btn" aria-label="Close" @click="close"><X/></button>
      </header>
      <label class="model-search">
        <Search/>
        <input ref="searchEl" v-model="search" type="search" aria-label="Search models" placeholder="Search by model or provider" autofocus/>
        <kbd>Esc</kbd>
      </label>
      <div class="history-results">
        <section v-for="group in groupedModels" :key="group.provider" class="model-group">
          <h3>{{ group.provider }} <em>{{ group.items.length }}</em></h3>
          <button v-for="m in group.items" :key="m.ref" :class="{ current: m.ref === currentModel }" @click="choose(m.ref)">
            <Cpu/><span><b>{{ m.name }}</b><small>{{ m.ref }}</small></span>
            <small v-if="m.ref === currentModel" class="model-current"><Check/>Current</small>
          </button>
        </section>
        <div v-if="!filteredModels.length" class="model-empty">
          <Cpu/>
          <b>No matching models</b>
          <span>Try another name, or add models in Settings.</span>
        </div>
      </div>
      <footer><button class="btn" @click="manageProviders"><Settings2/> Manage providers & models</button></footer>
    </div>
  </dialog>
</template>
