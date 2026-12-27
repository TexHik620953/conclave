<script setup>
import { ref, watchEffect } from 'vue'
import { CircleCheck, CircleHelp, Info, TriangleAlert, X } from '@lucide/vue'
import { store } from '../store'
import AppDialog from './AppDialog.vue'

const icons = { info: Info, error: TriangleAlert, success: CircleCheck, question: CircleHelp }
const stack = ref(null)
const focused = ref(false)
const hovered = ref(false)
const hidden = ref(document.hidden)
const opened = ref(false)
const remaining = new WeakMap()

function show() {
  store.toasts = []
  opened.value = true
}
function dismiss(id) {
  store.toasts = store.toasts.filter(n => n.id !== id)
  if (!stack.value?.contains(document.activeElement) || document.activeElement?.closest('.toast')?.dataset.id === String(id)) focused.value = false
}
defineExpose({ show })

// Keep the message area transparent to clicks on the page behind it.
watchEffect(cleanup => {
  if (!store.toasts.length || opened.value) return
  const visibility = () => { hidden.value = document.hidden }
  const move = e => {
    const box = stack.value?.getBoundingClientRect()
    hovered.value = !!box && e.clientX >= box.left && e.clientX <= box.right && e.clientY >= box.top && e.clientY <= box.bottom
  }
  visibility()
  document.addEventListener('visibilitychange', visibility)
  document.addEventListener('pointermove', move, { passive: true })
  cleanup(() => {
    document.removeEventListener('visibilitychange', visibility)
    document.removeEventListener('pointermove', move)
  })
})

watchEffect(cleanup => {
  const notices = store.toasts
  if (!notices.length) { hovered.value = focused.value = false; return }
  if (hidden.value || hovered.value || focused.value) return
  const start = performance.now()
  const timers = notices.map(n => {
    const duration = remaining.get(n) ?? (n.kind === 'error' || n.kind === 'question' ? 10000 : 4500)
    const timer = setTimeout(() => dismiss(n.id), duration)
    return () => {
      clearTimeout(timer)
      remaining.set(n, Math.max(0, duration - (performance.now() - start)))
    }
  })
  cleanup(() => timers.forEach(stop => stop()))
})
</script>

<template>
  <div ref="stack" class="toasts" aria-label="Notifications" @focusin="focused = true" @focusout="focused = false">
    <article v-for="n in opened ? [] : store.toasts" :key="n.id" :data-id="n.id" :class="['toast', n.kind]">
      <component :is="icons[n.kind]"/>
      <div :role="n.kind === 'error' ? 'alert' : 'status'" aria-atomic="true">
        <small><span>{{ n.source || 'Conclave' }}</span><b v-if="n.count > 1">×{{ n.count }}</b></small>
        <p>{{ n.message }}</p>
        <button v-if="n.message.length > 100 || n.message.includes('\n')" class="link-btn" @click="show">View full message</button>
      </div>
      <button class="dismiss-notice" aria-label="Dismiss notification" @click="dismiss(n.id)"><X/></button>
    </article>
  </div>
  <AppDialog :open="opened" panel-class="notices-modal" title-id="notices-title" fallback-focus=".notice-history" @close="opened = false">
    <header class="modal-head">
      <div><h3 id="notices-title">Recent notifications</h3><p>Last 30 updates across projects in this tab</p></div>
      <button class="modal-close" aria-label="Close notifications" @click="opened = false"><X/></button>
    </header>
    <div class="notice-list">
      <p v-if="!store.notifications.length">No recent notifications.</p>
      <article v-for="n in store.notifications" :key="n.id" :class="['notice-row', n.kind]">
        <component :is="icons[n.kind]"/>
        <div><small>{{ n.source || 'Conclave' }} <b v-if="n.count > 1">×{{ n.count }}</b> · {{ new Date(n.time).toLocaleTimeString() }}</small>
          <p>{{ n.message }}</p>
        </div>
      </article>
    </div>
    <footer><button class="btn small ghost" :disabled="!store.notifications.length" @click="store.notifications = []; store.toasts = []">Clear notifications</button></footer>
  </AppDialog>
</template>

<style>
.toasts { position: fixed; bottom: 20px; right: 20px; z-index: 60; width: min(368px, calc(100vw - 24px)); display: flex; flex-direction: column-reverse; gap: 8px; pointer-events: none; }
.app-shell:has(.chat-shell) ~ .toasts { bottom: auto; top: 76px; flex-direction: column; }
.toast, .notice-row { --notice-color: var(--accent-2); display: grid; align-items: start; gap: 10px; grid-template-columns: 20px minmax(0, 1fr); font: var(--body); overflow-wrap: anywhere; }
.toast { grid-template-columns: 20px minmax(0, 1fr) 32px; padding: 12px 8px 12px 14px; background: var(--panel-2); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: 0 8px 28px #0006; }
:is(.toast,.notice-row).error { --notice-color: var(--red); }
:is(.toast,.notice-row).success { --notice-color: var(--green); }
:is(.toast,.notice-row).question { --notice-color: var(--yellow); }
:is(.toast,.notice-row) > .lucide { color: var(--notice-color); width: 18px; height: 18px; }
:is(.toast,.notice-row) small { display: block; color: var(--muted); margin-bottom: 4px; }
.toast small { display: flex; gap: 6px; }
.toast small span { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.toast p { display: -webkit-box; -webkit-line-clamp: 4; -webkit-box-orient: vertical; overflow: hidden; }
.toast button { pointer-events: auto; }
.toast .link-btn { font: var(--caption); margin-top: 6px; }
.dismiss-notice { display: grid; place-items: center; margin-top: -6px; width: 32px; height: 32px; border-radius: 6px; color: var(--muted); }
.dismiss-notice:hover { background: var(--panel-3); color: var(--text); }
.notice-list { overflow: auto; padding: 0 20px; }
.notice-list > p { padding: 24px 0; color: var(--muted); }
.notice-row { padding-block: 16px; }
.notice-row + .notice-row { border-top: 1px solid var(--border-soft); }
.notice-row p { white-space: pre-wrap; user-select: text; }
.notices-modal footer { border-top: 1px solid var(--border-soft); padding: 12px 20px; text-align: right; }
@media (prefers-reduced-motion: no-preference) {
  .toast { animation: notice-in .16s ease-out; }
  @keyframes notice-in { from { opacity: 0; transform: translateX(12px); } }
}
@media (max-width: 640px), (max-height: 580px) {
  .toasts { bottom: 12px; right: 12px; }
  .toast:nth-child(n+2) { display: none; }
}
</style>
