<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Check, ChevronDown, Folder, Folders, Pin, Search } from '@lucide/vue'
import { store } from '../store'
import { pins } from '../workspacePins'
import { placeMenu } from '../placeMenu'
import { routePath } from '../routes'

const props = defineProps({
  records: { type: Array, default: () => [] },
})
const query = ref('')
const search = ref(null)
const normalize = text => text.trim().toLowerCase().replaceAll('\\', '/')
const sorted = computed(() => {
  const q = normalize(query.value)
  return props.records.filter(ws => !q || [ws.name, ws.key, ws.path].some(s => s && normalize(s).includes(q)))
    .sort((a,b) => Number(isCurrent(b)) - Number(isCurrent(a)) ||
      Number(pins.value.includes(b.id)) - Number(pins.value.includes(a.id)) || Date.parse(b.last_opened) - Date.parse(a.last_opened))
})
function parentPath(ws) {
  const i = Math.max(ws.path.lastIndexOf('/'), ws.path.lastIndexOf('\\'))
  return i > 0 && ws.path.slice(i+1) === ws.name ? ws.path.slice(0, i+1) : ws.path
}
const emit = defineEmits(['open', 'select', 'all'])

const open = ref(false)
const pill = ref(null)
const menu = ref(null)
const shortcut = /Mac/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'
function hotkey(e) {
  if (!(e.metaKey || e.ctrlKey) || e.code !== 'KeyK' || e.shiftKey || e.altKey ||
      pill.value?.closest('[inert]') || document.querySelector('dialog[open]')) return
  e.preventDefault()
  if (open.value) search.value?.select()
  else toggle()
}
onMounted(() => window.addEventListener('keydown', hotkey))
onBeforeUnmount(() => window.removeEventListener('keydown', hotkey))
function position() {
  if (menu.value) placeMenu(menu.value, pill.value, false, 480)
}

function close(restore = false) {
  if (!open.value) return
  open.value = false
  if (restore) nextTick(() => pill.value?.focus())
}
async function toggle() {
  if (open.value) {
    open.value = false
    return
  }
  query.value = ''
  open.value = true
  emit('open')
  await nextTick()
  const list = menu.value
  if (!list) return
  list.showPopover?.()
  position()
  search.value?.focus({ preventScroll: true })
}
watch(open, (shown, _, cleanup) => {
  if (!shown) return
  const observer = new ResizeObserver(position)
  observer.observe(pill.value)
  const scroll = e => { if (!menu.value?.contains(e.target)) close() }
  document.addEventListener('scroll', scroll, true)
  window.addEventListener('resize', position)
  cleanup(() => {
    observer.disconnect()
    document.removeEventListener('scroll', scroll, true)
    window.removeEventListener('resize', position)
  })
}, { flush: 'post' })
watch(sorted, position, { flush: 'post' })
function onFocusOut(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) close()
}
function onKeydown(event) {
  if (event.key === 'Escape' && open.value) {
    event.preventDefault()
    event.stopPropagation()
    close(true)
    return
  }
  if (!open.value) return
  if (event.isComposing) return
  if (event.key === 'Enter' && event.target === search.value) {
    const target = sorted.value.find(ws => !isCurrent(ws))
    if (target) select(event, target)
    return
  }
  const options = [search.value, ...menu.value.querySelectorAll('.project-option:not(.active)')]
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const index = options.indexOf(document.activeElement)
    const step = event.key === 'ArrowDown' ? 1 : -1
    options[(index + step + options.length) % options.length]?.focus()
  }
}
function isCurrent(ws) {
  return ws.id === store.workspace?.id || ws.path === store.workspace?.path
}
function select(event, ws) {
  if (event?.metaKey || event?.ctrlKey || event?.shiftKey || event?.altKey) return
  event?.preventDefault()
  const current = isCurrent(ws)
  close(current)
  emit('select', ws, current)
}
function openAll() {
  close()
  emit('all')
}
defineExpose({ close })
</script>

<template>
  <div class="project-switcher" @focusout="onFocusOut" @keydown="onKeydown">
    <button ref="pill" class="project-pill" type="button" :title="`${store.workspace.path} · ${shortcut}`"
      aria-haspopup="dialog" :aria-expanded="open" aria-label="Switch workspace" aria-keyshortcuts="Control+k Meta+k" @click="toggle">
      <span class="workspace-name">{{ store.workspace.project?.name }}</span><ChevronDown/>
    </button>
    <div v-if="open" ref="menu" popover="manual" class="project-menu" role="dialog" aria-label="Workspaces">
      <label class="project-menu-head">
        <Search/><input ref="search" v-model="query" placeholder="Find a project or path" aria-label="Find a project or path" spellcheck="false" autocomplete="off"/>
        <kbd>{{ shortcut }}</kbd>
      </label>
      <div class="project-options">
        <a v-for="ws in sorted" :key="ws.id" :href="routePath({ workspace: ws })"
          :class="['project-option', { active: isCurrent(ws) }]" :aria-current="isCurrent(ws) ? 'page' : undefined"
          :title="ws.path" @click="select($event, ws)" @keydown.space.prevent="select($event, ws)">
          <Pin v-if="pins.includes(ws.id)"/><Folder v-else/>
          <span><b>{{ ws.name }}</b><small><bdi>{{ parentPath(ws) }}</bdi></small></span>
          <Check v-if="isCurrent(ws)"/>
          <small v-else-if="ws.pending_questions" class="waiting">{{ ws.pending_questions }} pending</small>
          <small v-else-if="ws.active">Running</small>
        </a>
        <p v-if="!sorted.length" role="status">No matching projects</p>
      </div>
      <div class="project-menu-foot">
        <button type="button" class="project-option" @click="openAll">
          <Folders/><span><b>All workspaces</b></span>
        </button>
      </div>
    </div>
  </div>
</template>
