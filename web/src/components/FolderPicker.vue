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
    <div ref="listing" class="listing" :aria-busy="loading" role="group" aria-label="Subfolders">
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
dialog { padding: 24px; width: min(600px, calc(100vw - 24px)); max-height: calc(100dvh - 24px); border: 1px solid var(--border); background: var(--panel); color: var(--text); border-radius: 16px; }
dialog::backdrop { background: #030609aa; }
header, footer, .location, .listing button { display: flex; align-items: center; gap: 8px; }
header { justify-content: space-between; }
h2 { font: var(--dialog-title); }
label { display: block; margin: 16px 0 8px; color: var(--muted); font: var(--label); }
.icon-btn { flex: none; height: var(--control); width: var(--control); }
input { width: 100%; min-width: 0; border-radius: var(--radius-control); border: 1px solid var(--border); background: var(--bg); padding: 0 12px; font: var(--body); height: var(--control); }
.listing { margin: 12px 0; background: var(--bg-2); border: 1px solid var(--border-soft); border-radius: var(--radius); height: clamp(128px,36dvh,320px); padding: 8px; overflow: auto; }
.listing button { text-align: left; width: 100%; min-height: 40px; padding: 8px 12px; border-radius: 6px; color: var(--text); font: var(--body); }
.listing button:hover { color: var(--text); background: var(--panel-2); }
.listing button span { flex: 1; overflow-wrap: anywhere; }
.listing button svg:first-child { color: var(--accent); }
.listing button svg:last-child { color: var(--dim); }
p { color: var(--muted); padding: 12px; font-size: 13px; overflow-wrap: anywhere; }
[role=alert] { color: var(--red); padding: 10px 0 0; }
footer { margin-top: 24px; justify-content: flex-end; flex-wrap: wrap; }
@media(max-width: 550px) {
  dialog { padding: 16px; }
  input { font-size: 16px; }
  .location { display: grid; grid-template-columns: auto auto minmax(0, 1fr); }
  .location input { grid-column: 1 / -1; grid-row: 1; }
  .location button:last-child { justify-self: end; width: auto; padding-inline: 12px; gap: 8px; }
  .location button:last-child::before { content: 'Browse'; font: var(--label); }
  .listing { height: clamp(120px, 30dvh, 240px); }
  footer .btn { padding-inline: 12px; }
}
@media (min-width: 551px) and (max-height: 480px) {
  dialog[open] { width: min(760px, calc(100vw - 24px)); padding: 12px; }
  dialog[open]:has(#new-folder-name) { display: grid; grid-template-columns: minmax(0, 1fr) max(220px, 40%); column-gap: 16px; }
  header, [role=alert] { grid-column: 1 / -1; }
  label { margin: 8px 0 4px; }
  label[for=new-folder-name] { grid-area: 2 / 2; }
  #new-folder-name { grid-area: 3 / 2; }
  .listing { height: min(180px, calc(100dvh - 220px)); padding: 4px; margin: 8px 0 0; }
  footer { margin-top: 8px; align-self: end; }
  footer .btn { padding-inline: 12px; }
}
</style>
