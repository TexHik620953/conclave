<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { Check, ChevronDown } from '@lucide/vue'

const props = defineProps({
  modelValue: { default: '' },
  options: { type: Array, default: () => [] },
  disabled: Boolean,
  ariaLabel: { type: String, default: '' },
  placeholder: { type: String, default: '' },
})
const emit = defineEmits(['update:modelValue', 'change'])

const root = ref(null)
const trigger = ref(null)
const menu = ref(null)
const open = ref(false)

const normalizedOptions = computed(() => props.options.map(option => (
  option && typeof option === 'object' && 'value' in option
    ? option
    : { value: option, label: String(option) }
)))
const selected = computed(() => normalizedOptions.value.find(option => option.value === props.modelValue))
const selectedLabel = computed(() => selected.value?.label ?? (props.placeholder || String(props.modelValue ?? '')))

function toggle() {
  if (!props.disabled) open.value = !open.value
}
// Keep the list inside the dialog's focus order while escaping scrollable
// panels. Anchor the popup to the available side of the trigger.
function placeMenu() {
  const list = menu.value
  if (!list || !trigger.value) return
  const rect = trigger.value.getBoundingClientRect()
  const above = Math.floor(rect.top) - 16
  const below = innerHeight - Math.ceil(rect.bottom) - 16
  const up = below < Math.min(list.scrollHeight + 2, 280) && above > below
  list.style.minWidth = `${Math.min(Math.ceil(rect.width), innerWidth - 24)}px`
  list.style.maxHeight = `${Math.max(0, Math.min(280, up ? above : below))}px`
  list.style.left = `${Math.max(12, Math.min(Math.round(rect.left), innerWidth - list.offsetWidth - 12))}px`
  list.style.top = up ? 'auto' : `${Math.ceil(rect.bottom) + 4}px`
  list.style.bottom = up ? `${innerHeight - Math.floor(rect.top) + 4}px` : 'auto'
}
watch(open, (shown, _, onCleanup) => {
  if (!shown || !menu.value) return
  const list = menu.value
  list.showPopover?.()
  placeMenu()
  const current = list.querySelector('.app-select-option.active:not(:disabled)') || menuItems()[0]
  current?.focus({ preventScroll: true })
  if (current) list.scrollTop = current.offsetTop - Math.floor((list.clientHeight - current.offsetHeight) / 2)
  // A scroll that revealed the trigger can be delivered after the click.
  // Only dismiss when scrolling actually moves the anchor.
  const anchor = trigger.value.getBoundingClientRect()
  const onScroll = e => {
    if (e.target === list || !trigger.value) return
    const rect = trigger.value.getBoundingClientRect()
    if (rect.top !== anchor.top || rect.left !== anchor.left) close(true)
  }
  window.addEventListener('resize', placeMenu)
  document.addEventListener('scroll', onScroll, true)
  onCleanup(() => {
    window.removeEventListener('resize', placeMenu)
    document.removeEventListener('scroll', onScroll, true)
  })
}, { flush: 'post' })
function close(restore = false) {
  if (!open.value) return
  open.value = false
  if (restore) nextTick(() => trigger.value?.focus({ preventScroll: true }))
}
function choose(value) {
  close()
  trigger.value?.focus()
  if (value === props.modelValue) return
  emit('update:modelValue', value)
  emit('change', value)
}
function onFocusOut(event) {
  if (!root.value?.contains(event.relatedTarget)) close()
}
function menuItems() {
  return [...(menu.value?.querySelectorAll('.app-select-option:not(:disabled)') || [])]
}
function onKeydown(event) {
  if (event.key === 'Escape' && open.value) {
    event.preventDefault()
    event.stopPropagation()
    close(true)
    return
  }
  if (!open.value) return
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const items = menuItems()
    if (!items.length) return
    const index = items.indexOf(document.activeElement)
    const step = event.key === 'ArrowDown' ? 1 : -1
    items[(index + step + items.length) % items.length]?.focus()
  } else if (event.key === 'Home' || event.key === 'End') {
    event.preventDefault()
    const items = menuItems()
    if (!items.length) return
    items[event.key === 'Home' ? 0 : items.length - 1]?.focus()
  }
}
function onTriggerKeydown(event) {
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    event.stopPropagation()
    toggle()
  }
}
</script>

<template>
  <div ref="root" :class="['app-select', { open, disabled }]" @focusout="onFocusOut" @keydown="onKeydown">
    <button ref="trigger" type="button" class="app-select-trigger" :disabled="disabled"
      :title="selectedLabel" :aria-label="ariaLabel || undefined" aria-haspopup="listbox"
      :aria-expanded="open" @click="toggle" @keydown="onTriggerKeydown">
      <span class="app-select-value">{{ selectedLabel }}</span>
      <ChevronDown class="app-select-chevron"/>
    </button>
    <div v-if="open" ref="menu" class="app-select-menu" popover="manual" role="listbox" :aria-label="ariaLabel || undefined">
      <button v-for="option in normalizedOptions" :key="String(option.value)" type="button" role="option" tabindex="-1"
        :class="['app-select-option', { active: option.value === modelValue }]"
        :aria-selected="option.value === modelValue" :disabled="option.disabled" @click="choose(option.value)">
        <span>{{ option.label }}</span>
        <Check v-if="option.value === modelValue"/>
      </button>
    </div>
  </div>
</template>
