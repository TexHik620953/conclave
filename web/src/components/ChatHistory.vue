<script setup>
import { computed, nextTick, ref } from 'vue'
import { Check, ChevronDown, Cpu, MessageSquare, Pencil, Plus, Search, Trash2, Users, X } from '@lucide/vue'
import { deleteSession, newSession, openSession, renameSession, store, toast } from '../store'
import { modeLabel, newLabel, titleOf, transcripts } from '../conversations'

const dialog = ref(null)
const searchEl = ref(null)
const query = ref('')
const modelFilter = ref('')
const typeFilter = ref('')
const modelOpen = ref(false)
const modelButton = ref(null)
const modelMenu = ref(null)
const pending = ref(false)
const editing = ref('')
const draft = ref('')
const armed = ref('')
const active = computed(() => store.state?.session)
const currentMode = computed(() => active.value?.mode || 'build')

// Saved empty sessions from older builds stay out of the list. A current draft
// is not persisted yet, so it is inserted from live state and marked Draft.
const visible = computed(() => {
  const list = store.sessions.filter(s => s.has_chat || s.has_team || s.title !== 'New session' || s.id === active.value?.id).flatMap(transcripts)
  const current = active.value
  if (!current?.id || list.some(s => s.id === current.id)) return list
  return [{
    id: current.id,
    title: current.title || 'New session',
    mode: current.mode,
    model: current.model,
    updated_at: current.updated_at || current.created_at || new Date().toISOString(),
    draft: true,
  }, ...list]
})
const modelOptions = computed(() => [...new Set(visible.value.map(modelLabel).filter(Boolean))].sort((a, b) => a.localeCompare(b)))
const modelChoices = computed(() => [{ value: '', label: 'All models' }, ...modelOptions.value.map(m => ({ value: m, label: m }))])
const filtered = computed(() => {
  const needle = search.value.toLowerCase()
  return visible.value.filter(s => {
    if (typeFilter.value && s.mode !== typeFilter.value) return false
    if (modelFilter.value && modelLabel(s) !== modelFilter.value) return false
    return !needle || titleOf(s).toLowerCase().includes(needle)
  })
})
const buckets = ['Today', 'Yesterday', 'Previous 7 days', 'Older']
function bucket(value) {
  const date = new Date(value)
  const now = new Date()
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const time = date.getTime()
  if (time >= today) return 'Today'
  if (time >= today - 86400000) return 'Yesterday'
  if (time >= today - 7 * 86400000) return 'Previous 7 days'
  return 'Older'
}
const search = computed(() => query.value.trim())
const searching = computed(() => !!search.value || !!modelFilter.value || !!typeFilter.value)
const groups = computed(() => buckets
  .map(label => ({ label, items: filtered.value.filter(s => bucket(s.updated_at) === label) }))
  .filter(group => group.items.length))
const summary = computed(() => {
  const total = visible.value.length
  if (searching.value) return `${filtered.value.length} of ${total} ${total === 1 ? 'conversation' : 'conversations'}`
  return `${total} ${total === 1 ? 'conversation' : 'conversations'} in this project`
})
function relative(value) {
  const minutes = Math.round((Date.now() - new Date(value).getTime()) / 60000)
  if (!Number.isFinite(minutes)) return ''
  if (minutes < 1) return 'just now'
  if (minutes < 60) return `${minutes}m`
  const hours = Math.round(minutes / 60)
  if (hours < 24) return `${hours}h`
  const days = Math.round(hours / 24)
  if (days < 7) return `${days}d`
  return new Date(value).toLocaleDateString()
}
function modelLabel(session) { return session.mode === 'conclave' ? '' : (session.model || '').split('/').filter(Boolean).pop() || '' }
function isCurrent(s) { return s.id === active.value?.id && s.mode === currentMode.value }

function clearFilters() {
  typeFilter.value = ''
  query.value = ''
  modelFilter.value = ''
}
async function toggleModels() {
  if (modelOpen.value) {
    modelOpen.value = false
    return
  }
  modelOpen.value = true
  await nextTick()
  modelMenu.value?.querySelector('.model-option.active, .model-option')?.focus()
}
function closeModels(restore = false) {
  if (!modelOpen.value) return
  modelOpen.value = false
  if (restore) nextTick(() => modelButton.value?.focus())
}
function chooseModel(value) {
  modelFilter.value = value
  closeModels()
  modelButton.value?.focus()
}
function onModelFocusOut(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) closeModels()
}
function onModelKeydown(event) {
  if (event.key === 'Escape' && modelOpen.value) {
    event.preventDefault()
    event.stopPropagation()
    closeModels(true)
    return
  }
  if (!modelOpen.value) return
  const items = [...(modelMenu.value?.querySelectorAll('.model-option') || [])]
  if (!items.length) return
  const index = items.indexOf(document.activeElement)
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const step = event.key === 'ArrowDown' ? 1 : -1
    items[(index + step + items.length) % items.length]?.focus()
  } else if (event.key === 'Home' || event.key === 'End') {
    event.preventDefault()
    items[event.key === 'Home' ? 0 : items.length - 1]?.focus()
  }
}
function show() {
  closeModels()
  clearFilters()
  editing.value = ''
  armed.value = ''
  dialog.value.showModal()
  nextTick(() => searchEl.value?.focus())
}
function close() { dialog.value?.close() }
function onEsc(event) {
  if (editing.value) return
  event.preventDefault()
  close()
}
async function select(s) {
  if (pending.value) return
  if (isCurrent(s)) { close(); return }
  pending.value = true
  try { if (await openSession(s.id, s.mode)) close() } finally { pending.value = false }
}
async function remove(session) {
  // A draft is the active unsaved chat, not a history row to delete.
  if (!session || session.draft) return
  const id = session.id
  const wasActive = active.value?.id === id
  if (armed.value !== id) {
    armed.value = id
    setTimeout(() => { if (armed.value === id) armed.value = '' }, 3000)
    return
  }
  armed.value = ''
  pending.value = true
  try {
    if (await deleteSession(id)) {
      toast('Conversation deleted')
      if (wasActive) close()
    }
  } finally { pending.value = false }
}
function startRename(session) {
  editing.value = session.id
  draft.value = titleOf(session)
  nextTick(() => document.querySelector('.row-input')?.focus())
}
async function saveRename() {
  const id = editing.value
  if (!id) return
  const session = store.sessions.find(s => s.id === id) || (active.value?.id === id ? active.value : null)
  const next = draft.value.trim()
  editing.value = ''
  if (!next || !session || next === titleOf(session) || next === session.title) return
  if (await renameSession(id, next)) toast('Renamed')
}
function onEditKey(event) {
  if (event.key === 'Enter') { event.preventDefault(); saveRename() }
  if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); editing.value = '' }
}
function move(step) {
  const rows = [...dialog.value.querySelectorAll('.row-main')]
  if (!rows.length) return
  const index = rows.indexOf(document.activeElement)
  const next = index < 0 ? 0 : Math.min(rows.length - 1, Math.max(0, index + step))
  rows[next].focus()
}
defineExpose({ show, close })
</script>

<template>
  <dialog ref="dialog" class="history-dialog history-drawer" aria-labelledby="history-heading"
    @click.self="close" @keydown.esc="onEsc" @cancel.prevent="close">
    <div>
      <header class="drawer-head">
        <div>
          <h2 id="history-heading">History</h2>
          <p>{{ summary }}</p>
        </div>
        <button class="icon-btn" aria-label="Close history" title="Close (Esc)" @click="close"><X/></button>
      </header>

      <div class="drawer-tools" role="group" aria-label="Conversation type">
        <button v-for="mode in ['', 'build', 'conclave']" :key="mode" class="btn small" :class="{ primary: typeFilter === mode }"
          :aria-pressed="typeFilter === mode" @click="typeFilter = mode; modelFilter = ''">{{ mode ? modeLabel(mode) : 'All' }}</button>
      </div>
      <div class="drawer-tools">
        <label class="drawer-search">
          <Search/>
          <input ref="searchEl" v-model="query" type="search" placeholder="Search by title" aria-label="Search chats by title"
            @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)"/>
          <kbd>Esc</kbd>
        </label>
        <div v-if="typeFilter !== 'conclave'" class="drawer-model" @focusout="onModelFocusOut" @keydown="onModelKeydown">
          <button ref="modelButton" type="button" class="drawer-model-btn" aria-haspopup="listbox" :aria-expanded="modelOpen"
            :aria-label="`Filter by model: ${modelFilter || 'All models'}`" title="Filter by model" @click="toggleModels">
            <Cpu class="drawer-model-icon"/>
            <span>{{ modelFilter || 'All models' }}</span>
            <ChevronDown class="drawer-model-chevron"/>
          </button>
          <div v-if="modelOpen" ref="modelMenu" class="drawer-model-menu" role="listbox" aria-label="Models">
            <button v-for="choice in modelChoices" :key="choice.value" type="button" role="option"
              :class="['model-option', { active: choice.value === modelFilter }]" :aria-selected="choice.value === modelFilter"
              :title="choice.label" @click="chooseModel(choice.value)">
              <span>{{ choice.label }}</span>
              <Check v-if="choice.value === modelFilter"/>
            </button>
          </div>
        </div>
      </div>

      <div class="drawer-list" @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)">
        <section v-for="group in groups" :key="group.label" class="history-group">
          <h3><span>{{ group.label }}</span><em>{{ group.items.length }}</em></h3>
          <div v-for="s in group.items" :key="s.id + s.mode" :class="['history-row', { current: isCurrent(s) }]">
            <input v-if="editing === s.id" class="row-input" v-model="draft" maxlength="120" aria-label="Chat title"
              @keydown="onEditKey" @blur="saveRename"/>
            <button v-else class="row-main" :disabled="pending || store.busy" :aria-current="isCurrent(s) ? 'true' : undefined" @click="select(s)">
              <span :class="['row-icon', s.mode]"><Users v-if="s.mode === 'conclave'"/><MessageSquare v-else/></span>
              <span class="row-text">
                <b>{{ titleOf(s) }}</b>
                <small>
                  <span class="row-mode">{{ modeLabel(s.mode) }}</span>
                  <span v-if="s.draft" class="row-mode row-draft">Draft</span>
                  <span v-if="modelLabel(s)" class="row-model">{{ modelLabel(s) }}</span>
                  <span class="row-time" :title="s.updated_at ? new Date(s.updated_at).toLocaleString() : ''">{{ relative(s.updated_at) }}</span>
                </small>
              </span>
            </button>
            <div v-if="s.has_chat && s.has_team" title="Linked legacy transcripts share a title and storage">Linked</div>
            <div v-else-if="editing !== s.id" class="row-actions">
              <button title="Rename conversation" aria-label="Rename conversation" :disabled="pending || store.busy" @click="startRename(s)"><Pencil/></button>
              <button v-if="!s.draft" :class="{ danger: armed === s.id }" :title="armed === s.id ? 'Confirm deletion' : 'Delete chat'"
                :aria-label="armed === s.id ? 'Confirm deletion' : 'Delete chat'" :disabled="pending || store.busy" @click="remove(s)">
                <Trash2 v-if="armed !== s.id"/><span v-else>Delete?</span>
              </button>
            </div>
          </div>
        </section>
        <div v-if="!filtered.length" class="drawer-empty">
          <Search/>
          <b>No conversations found</b>
          <span v-if="search && modelFilter">No titles match “{{ search }}” for {{ modelFilter }}.</span>
          <span v-else-if="search">Nothing matches “{{ search }}”. Try a different title.</span>
          <span v-else-if="modelFilter">No chats use {{ modelFilter }}.</span>
          <span v-else>Conversations appear here after the first message.</span>
          <button v-if="searching" class="btn small ghost" @click="clearFilters">Clear filters</button>
        </div>
      </div>

      <footer class="drawer-foot">
        <button class="btn primary drawer-new" :disabled="store.busy" @click="close(); newSession(typeFilter || currentMode)"><Plus/>{{ newLabel(typeFilter || currentMode) }}</button>
        <span class="drawer-hint">↑↓ to browse · Enter to open · Esc to close</span>
      </footer>
    </div>
  </dialog>
</template>
