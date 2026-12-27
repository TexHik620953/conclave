<script setup>
import { ref, watch } from 'vue'
import { MoreHorizontal } from '@lucide/vue'
import { taskTransitions, transitionLabel } from '../boardFormat'
import { placeMenu } from '../placeMenu'

defineProps({ task: Object })
const emit = defineEmits(['move'])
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
  list.showPopover?.()
  const position = () => placeMenu(list, trigger.value, true)
  position()
  list.querySelector('button:enabled')?.focus({ preventScroll: true })
  const scroll = e => { if (!list.contains(e.target)) open.value = false }
  window.addEventListener('resize', position)
  document.addEventListener('scroll', scroll, true)
  cleanup(() => {
    window.removeEventListener('resize', position)
    document.removeEventListener('scroll', scroll, true)
  })
}, { flush: 'post' })
function step(offset) {
  const items = [...menu.value.querySelectorAll('button:enabled')]
  items[(items.indexOf(document.activeElement) + offset + items.length) % items.length]?.focus()
}
</script>

<template>
  <div class="card-actions-wrap" @click.stop @focusout="!$event.currentTarget.contains($event.relatedTarget) && (open = false)" @keydown.esc.stop.prevent="close">
    <button ref="trigger" class="card-actions-btn" :aria-label="`Actions for ${task.id}`" aria-haspopup="menu" :aria-expanded="open" @click="open = !open"><MoreHorizontal/></button>
    <div v-if="open" ref="menu" class="card-actions-menu" popover="manual" role="menu" :aria-label="`Move ${task.id}`"
      @keydown.down.prevent="step(1)" @keydown.up.prevent="step(-1)">
      <button v-for="target in taskTransitions(task)" :key="target" role="menuitem" @click="close(); emit('move', task, target)">{{ transitionLabel(task, target) }}</button>
      <button v-if="!taskTransitions(task).length" role="menuitem" disabled>No transitions</button>
    </div>
  </div>
</template>
