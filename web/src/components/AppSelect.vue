<script setup>
import { computed, nextTick, ref } from 'vue'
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

async function toggle() {
  if (props.disabled) return
  if (open.value) { open.value = false; return }
  open.value = true
  await nextTick()
  menu.value?.querySelector('.app-select-option.active, .app-select-option:not(:disabled)')?.focus()
}
function close(restore = false) {
  if (!open.value) return
  open.value = false
  if (restore) nextTick(() => trigger.value?.focus())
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
    <div v-if="open" ref="menu" class="app-select-menu" role="listbox" :aria-label="ariaLabel || undefined">
      <button v-for="option in normalizedOptions" :key="String(option.value)" type="button" role="option"
        :class="['app-select-option', { active: option.value === modelValue }]"
        :aria-selected="option.value === modelValue" :disabled="option.disabled" @click="choose(option.value)">
        <span>{{ option.label }}</span>
        <Check v-if="option.value === modelValue"/>
      </button>
    </div>
  </div>
</template>
