import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { readRoute, routePath } from '../routes'
import { closeWorkspace, openSession, openWorkspace, store, toast } from '../store'

// URL <-> store synchronization: restores workspace/session/view from the
// address bar and pushes route changes back to history. Route params are kept
// as plain strings so back/forward can restore filters and open detail views.
export function useWorkspaceRoute({
  globalConfigOpen,
  modelPicker,
  historyPanel,
  closeMenu,
  closeWorkspaceMenu,
  loadRecent,
  workspaceRecords,
  recentError,
  fontsReady,
}) {
  const restoring = ref(false)
  const ready = ref(false)
  let navigating = false
  let restorePending = false
  const session = computed(() => store.state?.session)

  function syncRoute(replace = false) {
    const path = routePath(store, globalConfigOpen.value)
    if (path === location.pathname + location.search + location.hash) return
    if (replace) history.replaceState(null, '', path)
    else {
      const parent = location.pathname
      const detail = /\/(board|questions)$/.test(parent) && path.startsWith(parent + '/')
      history.pushState(detail ? { parent } : null, '', path)
    }
  }

  async function restoreRoute() {
    if (navigating) { restorePending = true; return }
    navigating = true
    restoring.value = true
    const route = readRoute(new URL(location.href))
    if (route.legacy) history.replaceState(null, '', '/')
    modelPicker.value?.close()
    store.logsOpen = false
    historyPanel.value?.close()
    closeMenu()
    closeWorkspaceMenu()
    try {
      globalConfigOpen.value = route.global
      store.configTab = route.tab
      if (!route.workspace && !route.legacy) {
        closeWorkspace()
        if (!route.global) await loadRecent()
        return
      }
      const field = route.byId ? 'id' : 'slug'
      if (route.legacy || store.workspace?.[field] !== route.workspace) {
        if (!route.legacy && !await loadRecent()) throw new Error(recentError.value)
        const path = route.legacy || workspaceRecords.value.find(ws => ws[field] === route.workspace)?.path
        if (!path) throw new Error('Workspace not found. Open its folder to reconnect.')
        await openWorkspace(path, false)
      }
      const mode = ['build', 'conclave'].includes(route.mode) ? route.mode : ''
      if ((route.session && route.session !== session.value?.id) || (mode && mode !== session.value?.mode)) {
        if (!await openSession(route.session, mode)) return
      }
      store.view = route.view
      store.openTaskId = route.task
      store.openQuestionId = route.question
      store.boardFilter = route.filter
      store.boardRun = route.run
    } catch (e) {
      toast(e.message, 'error')
      closeWorkspace()
      if (route.legacy) await loadRecent()
    } finally {
      if (!ready.value) await fontsReady()
      navigating = false
      restoring.value = false
      ready.value = true
      if (restorePending) {
        restorePending = false
        restoreRoute()
      } else syncRoute(true)
    }
  }

  onMounted(() => window.addEventListener('popstate', restoreRoute))
  onBeforeUnmount(() => window.removeEventListener('popstate', restoreRoute))

  watch(() => routePath(store, globalConfigOpen.value), (path, previous) => {
    closeMenu()
    closeWorkspaceMenu()
    if (!navigating) {
      const closing = /\/(board|questions)$/.test(path) && previous.startsWith(path + '/')
      if (closing && history.state?.parent === path) history.back()
      else syncRoute(closing)
    }
  })

  return {
    ready,
    restoring,
    restoreRoute,
    syncRoute,
    isNavigating: () => navigating,
  }
}
