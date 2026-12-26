<script setup>
import { nextTick, ref } from 'vue'
import { Check, ChevronsUpDown, Folder, FolderOpen } from '@lucide/vue'
import { store } from '../store'

defineProps({
  records: { type: Array, default: () => [] },
})
const emit = defineEmits(['open', 'select', 'all'])

const open = ref(false)
const pill = ref(null)
const menu = ref(null)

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
  open.value = true
  emit('open')
  await nextTick()
  menu.value?.querySelector('.project-option.active, .project-option')?.focus()
}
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
  const options = [...(menu.value?.querySelectorAll('.project-option') || [])]
  if (!options.length) return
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
    <button ref="pill" class="project-pill" type="button" :title="store.workspace.path"
      aria-haspopup="menu" :aria-expanded="open" aria-label="Switch workspace" @click="toggle">
      <Folder/><b>{{ store.workspace.project?.name }}</b><ChevronsUpDown/>
    </button>
    <div v-if="open" ref="menu" class="project-menu" role="menu" aria-label="Workspaces">
      <span class="project-menu-head">Workspaces</span>
      <button v-for="ws in records" :key="ws.id || ws.path" type="button" role="menuitem"
        :class="['project-option', { active: isCurrent(ws) }]" @click="select($event, ws)">
        <Folder/><span><b>{{ ws.name }}</b><small>{{ ws.path }}</small></span>
        <Check v-if="isCurrent(ws)"/>
      </button>
      <div class="project-menu-foot">
        <button type="button" role="menuitem" class="project-option" @click="openAll">
          <FolderOpen/><span><b>All workspaces</b><small>Open the workspace picker</small></span>
        </button>
      </div>
    </div>
  </div>
</template>
