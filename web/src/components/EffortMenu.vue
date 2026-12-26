<script setup>
import { nextTick, ref, watch } from 'vue'
import { Check, ChevronDown } from '@lucide/vue'
import { store, switchEffort } from '../store'

const props = defineProps({
  value: { type: String, default: 'medium' },
  disabled: Boolean,
})
const efforts = ['low', 'medium', 'high', 'ultra']
const open = ref(false)
const button = ref(null)
const menu = ref(null)

async function toggle() {
  if (props.disabled || store.busy) return
  if (open.value) {
    open.value = false
    return
  }
  open.value = true
  await nextTick()
  menu.value?.querySelector('.effort-option.active, .effort-option')?.focus()
}
function close(restore = false) {
  if (!open.value) return
  open.value = false
  if (restore) nextTick(() => button.value?.focus())
}
async function choose(value) {
  close()
  button.value?.focus()
  if (value === props.value) return
  await switchEffort(value)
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
  const items = [...(menu.value?.querySelectorAll('.effort-option') || [])]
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
watch(() => store.busy, busy => { if (busy) close() })
</script>

<template>
  <div class="effort-wrap" @focusout="onFocusOut" @keydown="onKeydown">
    <button ref="button" type="button" class="effort" aria-label="Reasoning effort" title="Reasoning effort"
      aria-haspopup="listbox" :aria-expanded="open" :disabled="disabled" @click="toggle">
      <span>{{ value || 'medium' }}</span><ChevronDown class="effort-chevron"/>
    </button>
    <div v-if="open" ref="menu" class="effort-menu" role="listbox" aria-label="Reasoning effort">
      <button v-for="item in efforts" :key="item" type="button" role="option"
        :class="['effort-option', { active: value === item }]" :aria-selected="value === item"
        @click="choose(item)">
        <span>{{ item }}</span>
        <Check v-if="value === item"/>
      </button>
    </div>
  </div>
</template>
