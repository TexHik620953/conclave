<script setup>
import { computed, nextTick, ref } from 'vue'
import { ArrowRight, ArrowUp, ChevronRight, Folder, House, X } from '@lucide/vue'
import { api } from '../api'
import { openWorkspace } from '../store'

const dialog = ref(null)
const locationInput = ref(null)
const folderName = ref(null)
const listing = ref(null)
const creating = ref(false)
const path = ref('')
const name = ref('')
const directory = ref(null)
const error = ref('')
const loading = ref(false)
const busy = ref(false)
let request = 0
const validName = computed(() => !!name.value.trim() && !/[/\\]/.test(name.value) && !['.', '..'].includes(name.value.trim()))
const dirty = computed(() => path.value.trim() !== directory.value?.path)
function child(parent, leaf) {
  const separator = parent.includes('\\') ? '\\' : '/'
  return parent.replace(/[\\/]$/, '') + separator + leaf
}
async function browse(target) {
  const version = ++request
  error.value = ''
  loading.value = true
  try {
    const data = await api.fs(target)
    if (version !== request) return
    directory.value = data
    path.value = data.path
    listing.value.scrollTop = 0
    await nextTick()
    if (version === request && document.activeElement === locationInput.value) locationInput.value.select()
  } catch (e) {
    if (version === request) error.value = e.message
  } finally {
    if (version === request) loading.value = false
  }
}
async function show(create) {
  creating.value = create
  name.value = ''
  path.value = directory.value?.path || ''
  dialog.value.showModal()
  browse(path.value)
  await nextTick()
  if (create) folderName.value.focus()
  else locationInput.value.select()
}
async function submit() {
  if (busy.value || loading.value || !path.value.trim() || (creating.value && !validName.value)) return
  const target = creating.value ? child(path.value.trim(), name.value.trim()) : path.value.trim()
  busy.value = true
  error.value = ''
  try { await openWorkspace(target, creating.value) }
  catch (e) { error.value = e.message }
  finally { busy.value = false }
}
defineExpose({ show })
</script>

<template>
  <dialog ref="dialog" aria-labelledby="picker-title" @cancel="busy && $event.preventDefault()" @close="request++">
    <header>
      <h2 id="picker-title">{{ creating ? 'Create a project folder' : 'Open a project folder' }}</h2>
      <button class="icon-btn" aria-label="Close" :disabled="busy" @click="dialog.close()"><X/></button>
    </header>
    <label for="workspace-path">{{ creating ? 'Parent folder' : 'Folder path' }}</label>
    <form class="location" @submit.prevent="browse(path.trim())">
      <button type="button" class="icon-btn" title="Home folder" aria-label="Home folder" :disabled="busy" @click="browse('')"><House/></button>
      <button type="button" class="icon-btn" title="Parent folder" aria-label="Parent folder" :disabled="busy || !directory || directory.path === directory.parent" @click="browse(directory.parent)"><ArrowUp/></button>
      <input id="workspace-path" ref="locationInput" v-model="path" :disabled="busy" spellcheck="false" autocomplete="off" placeholder="Paste a folder path" @input="request++; loading = false; error = ''"/>
      <button class="icon-btn" title="Browse this path" aria-label="Browse this path" :disabled="busy || !path.trim()"><ArrowRight/></button>
    </form>
    <div ref="listing" class="listing" :aria-busy="loading">
      <p v-if="loading" role="status">Reading folders…</p>
      <p v-else-if="dirty">Press Enter to browse this path.</p>
      <p v-else-if="!directory?.dirs?.length">No visible subfolders</p>
      <template v-else>
        <button v-for="dir in directory.dirs" :key="dir" :disabled="busy" @click="browse(child(directory.path, dir))">
          <Folder/><span>{{ dir }}</span><ChevronRight/>
        </button>
      </template>
    </div>
    <template v-if="creating">
      <label for="new-folder-name">New folder name</label>
      <input id="new-folder-name" ref="folderName" v-model="name" :disabled="busy" autocomplete="off" placeholder="my-project" @input="error = ''" @keydown.enter.prevent="submit"/>
      <p v-if="name.trim() && !validName" role="alert">Enter a single folder name.</p>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
    <footer>
      <button class="btn ghost" :disabled="busy" @click="dialog.close()">Cancel</button>
      <button class="btn primary" :disabled="busy || loading || !path.trim() || (creating && !validName)" @click="submit">
        {{ busy ? 'Opening…' : creating ? 'Create & open' : 'Open folder' }}
      </button>
    </footer>
  </dialog>
</template>

<style scoped>
dialog { padding: clamp(16px,4vw,24px); width: min(570px,94vw); max-height: 92dvh; border: 1px solid var(--border); background: var(--panel); color: var(--text); border-radius: 16px; }
dialog::backdrop { background: #030609aa; }
header, footer, .location, .listing button { display: flex; align-items: center; gap: 8px; }
header { justify-content: space-between; }
h2 { font-size: 19px; font-weight: 600; letter-spacing: -.025em; }
label { display: block; margin: 18px 0 7px; color: var(--muted); font-size: 13px; }
.icon-btn { flex: none; height: 38px; width: 36px; }
input { width: 100%; min-width: 0; border-radius: 8px; border: 1px solid var(--border); background: var(--bg); padding: 9px 10px; font-size: 13px; }
.listing { margin: 12px 0; background: var(--bg-2); border: 1px solid var(--border-soft); border-radius: 10px; height: clamp(130px,32dvh,310px); padding: 6px; overflow: auto; }
.listing button { text-align: left; width: 100%; padding: 10px; border-radius: 6px; color: var(--muted); }
.listing button:hover { color: var(--text); background: var(--panel-2); }
.listing button span { flex: 1; overflow-wrap: anywhere; }
.listing button svg:first-child { color: var(--accent); }
p { color: var(--muted); padding: 12px; font-size: 13px; overflow-wrap: anywhere; }
[role=alert] { color: var(--red); padding: 10px 0 0; }
footer { margin-top: 20px; justify-content: flex-end; }
@media(max-width: 550px) { input { font-size: 16px; } .location { gap: 4px; } }
</style>
