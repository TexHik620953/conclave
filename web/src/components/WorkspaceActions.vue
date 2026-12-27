<script setup>
import { ref, watch } from 'vue'
import { Copy, Ellipsis, ListMinus, MessageSquare, Trash2, Users } from '@lucide/vue'
import { placeMenu } from '../placeMenu'
import { routePath } from '../routes'
import { toast } from '../store'

const props = defineProps({ workspace: Object, busy: Boolean })
const emit = defineEmits(['open', 'remove'])
const trigger = ref(null)
const menu = ref(null)
const open = ref(false)
function close() {
  open.value = false
  trigger.value.focus({ preventScroll: true })
}
watch(open, (shown, _, cleanup) => {
  if (!shown) return
  const list = menu.value
  list.showPopover()
  placeMenu(list, trigger.value, true)
  list.querySelector('a').focus({ preventScroll: true })
  const dismiss = e => { if (!list.contains(e.target)) open.value = false }
  document.addEventListener('scroll', dismiss, true)
  window.addEventListener('resize', dismiss)
  cleanup(() => {
    document.removeEventListener('scroll', dismiss, true)
    window.removeEventListener('resize', dismiss)
  })
}, { flush: 'post' })
function step(offset) {
  const items = [...menu.value.querySelectorAll('a,button:enabled')]
  items[(items.indexOf(document.activeElement) + offset + items.length) % items.length]?.focus()
}
async function copyPath() {
  close()
  try {
    await navigator.clipboard.writeText(props.workspace.path)
    toast('Project path copied', 'success')
  } catch { toast('Could not copy the path.', 'error') }
}
</script>

<template>
  <div @focusout="!$event.currentTarget.contains($event.relatedTarget) && (open = false)" @keydown.esc.stop.prevent="close">
    <button ref="trigger" class="icon-btn" :aria-label="`Actions for ${workspace.name}`" title="Project actions"
      aria-haspopup="menu" :aria-expanded="open" :disabled="busy" @click="open = !open"><Ellipsis/></button>
    <div v-if="open" ref="menu" popover="manual" role="menu" :aria-label="workspace.name" class="project-actions"
      @keydown.down.prevent="step(1)" @keydown.up.prevent="step(-1)">
      <small>{{ workspace.path }}</small>
      <a v-for="mode in ['build', 'conclave']" :key="mode" role="menuitem"
        :href="routePath({ workspace, view: 'chat', state: { session: { mode } } })" @click="close(); emit('open', $event, mode)">
        <MessageSquare v-if="mode === 'build'"/><Users v-else/>Open {{ mode === 'build' ? 'Chat' : 'Team' }}
      </a>
      <button role="menuitem" @click="copyPath"><Copy/>Copy path</button>
      <hr/>
      <small v-if="workspace.active || workspace.running_agents">Stop active work before removing this project.</small>
      <button role="menuitem" :disabled="workspace.active || !!workspace.running_agents" @click="close(); emit('remove', false)"><ListMinus/>Remove from list</button>
      <button v-if="workspace.can_trash" role="menuitem" class="danger" :disabled="workspace.active || !!workspace.running_agents" @click="close(); emit('remove', true)"><Trash2/>Delete project…</button>
    </div>
  </div>
</template>

<style scoped>
.icon-btn { background: transparent; color: var(--dim); }
.icon-btn:hover, .icon-btn[aria-expanded=true] { color: var(--text); background: var(--panel-3); }
.project-actions { position: fixed; inset: auto; margin: 0; width: min(264px, calc(100vw - 24px)); padding: 6px; border: 1px solid var(--border); border-radius: 12px; color: var(--text); background: var(--panel); box-shadow: 0 16px 40px #0007; overscroll-behavior: contain; }
small { display: block; color: var(--dim); overflow-wrap: anywhere; padding: 6px 10px; }
hr { border: 0; border-top: 1px solid var(--border); margin: 6px; }
[role=menuitem] { display: flex; align-items: center; gap: 10px; width: 100%; padding: 9px 10px; font: var(--label); border-radius: 6px; color: inherit; text-decoration: none; }
[role=menuitem]:is(:hover,:focus-visible):not(:disabled) { background: var(--panel-2); }
.danger { color: var(--red); }
button:disabled { opacity: .5; }
@media(max-width: 760px) { .icon-btn { height: 40px; width: 40px; } }
</style>
