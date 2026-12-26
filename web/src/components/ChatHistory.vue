<script setup>
import { computed, nextTick, ref } from 'vue'
import { MessageSquare, Pencil, Plus, Search, Trash2, Users, X } from '@lucide/vue'
import { deleteSession, newSession, openSession, renameSession, store, toast } from '../store'

const dialog = ref(null)
const searchEl = ref(null)
const query = ref('')
const pending = ref(false)
const editing = ref('')
const draft = ref('')
const armed = ref('')
const active = computed(() => store.state?.session)

// Saved empty sessions from older builds stay out of the list. A current draft
// is not persisted yet, so it is inserted from live state and marked Draft.
const visible = computed(() => {
  const list = store.sessions.filter(s => s.title !== 'New session' || s.id === active.value?.id)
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
const filtered = computed(() => {
  const search = query.value.toLowerCase().trim()
  return visible.value.filter(s => `${s.title} ${s.model} ${s.mode}`.toLowerCase().includes(search))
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
const groups = computed(() => buckets
  .map(label => ({ label, items: filtered.value.filter(s => bucket(s.updated_at) === label) }))
  .filter(group => group.items.length))
const summary = computed(() => {
  const total = visible.value.length
  if (search.value) return `${filtered.value.length} of ${total} ${total === 1 ? 'chat' : 'chats'}`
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
function modeLabel(session) { return session.mode === 'conclave' ? 'Team' : 'Chat' }
function titleOf(session) { return !session.title || session.title === 'New session' ? 'Untitled chat' : session.title }
function modelLabel(session) { return (session.model || '').split('/').filter(Boolean).pop() || '' }
function isDraft(session) { return session.draft || !session.title || session.title === 'New session' }

function show() {
  query.value = ''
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
async function select(id) {
  if (pending.value) return
  if (active.value?.id === id) { close(); return }
  pending.value = true
  try { if (await openSession(id)) close() } finally { pending.value = false }
}
async function remove(id) {
  if (armed.value !== id) {
    armed.value = id
    setTimeout(() => { if (armed.value === id) armed.value = '' }, 3000)
    return
  }
  armed.value = ''
  pending.value = true
  try {
    if (await deleteSession(id)) {
      toast('Chat deleted')
      if (active.value?.id === id) close()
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
          <h2 id="history-heading">Chats</h2>
          <p>{{ summary }}</p>
        </div>
        <button class="icon-btn" aria-label="Close history" title="Close (Esc)" @click="close"><X/></button>
      </header>

      <label class="drawer-search">
        <Search/>
        <input ref="searchEl" v-model="query" type="search" placeholder="Search by title or model" aria-label="Search chats"
          @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)"/>
        <kbd>Esc</kbd>
      </label>

      <div class="drawer-list" @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)">
        <section v-for="group in groups" :key="group.label" class="history-group">
          <h3><span>{{ group.label }}</span><em>{{ group.items.length }}</em></h3>
          <div v-for="s in group.items" :key="s.id" :class="['history-row', { current: s.id === active?.id }]">
            <input v-if="editing === s.id" class="row-input" v-model="draft" maxlength="120" aria-label="Chat title"
              @keydown="onEditKey" @blur="saveRename"/>
            <button v-else class="row-main" :disabled="pending || store.busy" :aria-current="s.id === active?.id ? 'true' : undefined" @click="select(s.id)">
              <span :class="['row-icon', s.mode]"><Users v-if="s.mode === 'conclave'"/><MessageSquare v-else/></span>
              <span class="row-text">
                <b>{{ titleOf(s) }}</b>
                <small>
                  <span class="row-mode">{{ modeLabel(s) }}</span>
                  <span v-if="isDraft(s)" class="row-mode row-draft">Draft</span>
                  <span v-if="modelLabel(s)" class="row-model">{{ modelLabel(s) }}</span>
                  <span class="row-time">{{ relative(s.updated_at) }}</span>
                </small>
              </span>
            </button>
            <div v-if="editing !== s.id" class="row-actions">
              <button title="Rename chat" aria-label="Rename chat" :disabled="pending || store.busy" @click="startRename(s)"><Pencil/></button>
              <button :class="{ danger: armed === s.id }" :title="armed === s.id ? 'Confirm deletion' : 'Delete chat'"
                :aria-label="armed === s.id ? 'Confirm deletion' : 'Delete chat'" :disabled="pending || store.busy" @click="remove(s.id)">
                <Trash2 v-if="armed !== s.id"/><span v-else>Delete?</span>
              </button>
            </div>
          </div>
        </section>
        <div v-if="!filtered.length" class="drawer-empty">
          <Search/>
          <b>No chats found</b>
          <span v-if="search">Nothing matches “{{ search }}”. Try a different title or model.</span>
          <span v-else>Start a chat and it will appear here after the first message.</span>
        </div>
      </div>

      <footer class="drawer-foot">
        <button class="btn primary drawer-new" :disabled="store.busy" @click="close(); newSession()"><Plus/>New chat</button>
        <span class="drawer-hint">↑↓ to browse · Enter to open · Esc to close</span>
      </footer>
    </div>
  </dialog>
</template>
