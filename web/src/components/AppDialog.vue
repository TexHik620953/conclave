<script>
const dialogStack = []
let nextDialogId = 0
</script>

<script setup>
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { store } from '../store'

const props = defineProps({
  open: Boolean,
  panelClass: { type: String, default: '' },
  backdropClass: { type: String, default: '' },
  titleId: { type: String, default: '' },
  initialFocus: { type: String, default: '' },
  fallbackFocus: { type: String, default: '' },
  closeOnBackdrop: { type: Boolean, default: true },
})
const emit = defineEmits(['close'])

const panel = ref(null)
const id = ++nextDialogId
let previousFocus = null
let listening = false

function focusables() {
  const root = panel.value
  if (!root) return []
  return [...root.querySelectorAll(
    'a[href], summary, button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])'
  )].filter(el => !el.hasAttribute('hidden') && el.getClientRects().length > 0)
}

function onKeydown(event) {
  if (event.defaultPrevented || dialogStack[dialogStack.length - 1] !== id) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    emit('close')
    return
  }
  if (event.key !== 'Tab') return
  const items = focusables()
  if (!items.length) {
    event.preventDefault()
    panel.value?.focus()
    return
  }
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement
  if (event.shiftKey) {
    if (active === first || active === panel.value || !panel.value?.contains(active)) {
      event.preventDefault()
      last.focus()
    }
  } else if (active === last || !panel.value?.contains(active)) {
    event.preventDefault()
    first.focus()
  }
}

function syncInert() {
  const inert = dialogStack.length > 0
  document.querySelectorAll('.app-shell, .global-config-page').forEach(el => {
    if (inert) el.setAttribute('inert', '')
    else el.removeAttribute('inert')
  })
}

function attach() {
  if (listening) return
  listening = true
  dialogStack.push(id)
  // Nested menus and selects handle Escape before the surrounding dialog.
  document.addEventListener('keydown', onKeydown)
  syncInert()
}

function detach() {
  if (!listening) return
  listening = false
  document.removeEventListener('keydown', onKeydown)
  const index = dialogStack.indexOf(id)
  if (index >= 0) dialogStack.splice(index, 1)
  syncInert()
}

function restoreFocus() {
  const isPageRoot = previousFocus === document.body || previousFocus === document.documentElement
  let target = previousFocus && !isPageRoot && previousFocus.isConnected && !previousFocus.closest?.('[inert]') ? previousFocus : null
  if (!target && props.fallbackFocus) target = document.querySelector(props.fallbackFocus)
  if (target?.focus) nextTick(() => target.focus())
}

watch(() => props.open, async open => {
  if (open) {
    previousFocus = document.activeElement
    attach()
    await nextTick()
    const root = panel.value
    if (!root) return
    const target = (props.initialFocus && root.querySelector(props.initialFocus)) || root
    target.focus?.()
  } else if (listening) {
    detach()
    restoreFocus()
  }
}, { flush: 'post', immediate: true })

onBeforeUnmount(() => {
  if (!listening) return
  detach()
  restoreFocus()
})

function onBackdrop(event) {
  if (props.closeOnBackdrop && event.target === event.currentTarget) emit('close')
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" :class="['modal-backdrop', 'app-dialog-backdrop', backdropClass]" :data-mode="store.state?.session?.mode" @mousedown.self="onBackdrop">
      <div ref="panel" :class="['modal', panelClass]" role="dialog" aria-modal="true" :aria-labelledby="titleId || undefined" tabindex="-1">
        <slot/>
      </div>
    </div>
  </Teleport>
</template>
