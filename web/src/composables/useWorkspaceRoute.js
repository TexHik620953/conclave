import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { readRoute, routePath } from '../routes'
import { closeWorkspace, openSession, openWorkspace, store, toast } from '../store'

function opensDetail(parent, path) {
  const list = parent.split('?')[0]
  return /\/(board|questions)$/.test(list) && path.startsWith(list + '/')
}

// URL <-> store synchronization: restores workspace/session/view from the
// address bar and pushes route changes back to history. Route params are kept
// as plain strings so back/forward can restore filters and open detail views.
export function useWorkspaceRoute({
  globalConfigOpen,
  modelPicker,
  historyPanel,
  closeMenu,
  closeWorkspaceMenu,
  canLeaveSettings,
  loadRecent,
  workspaceRecords,
  recentError,
  fontsReady,
}) {
  const restoring = ref(false)
  const ready = ref(false)
  let navigating = false
  let restorePending = false
  let position = history.state?.position ?? 0
  const session = computed(() => store.state?.session)

  function syncRoute(replace = false) {
    const path = routePath(store, globalConfigOpen.value)
    if (path === location.pathname + location.search + location.hash && history.state?.position === position) return
    if (replace) history.replaceState({ position }, '', path)
    else {
      const parent = location.pathname + location.search
      const state = { position: ++position }
      if (opensDetail(parent, path)) state.parent = parent
      history.pushState(state, '', path)
    }
  }

  async function restoreRoute() {
    if (navigating) { restorePending = true; return }
    if (ready.value && history.state?.position === position && routePath(store, globalConfigOpen.value) === location.pathname + location.search + location.hash) return
    navigating = true
    // Undo a cancelled traversal in place. Pushing a new entry here would
    // erase Forward history and duplicate the editor in the Back list.
    if (ready.value && !await canLeaveSettings()) {
      navigating = false
      restorePending = false
      const delta = position - history.state?.position
      if (delta) history.go(delta)
      else syncRoute(true)
      return
    }
    position = history.state?.position ?? 0
    restoring.value = true
    const route = readRoute(new URL(location.href))
    modelPicker.value?.close()
    store.logsOpen = false
    historyPanel.value?.close()
    closeMenu()
    closeWorkspaceMenu()
    try {
      globalConfigOpen.value = route.global
      store.configTab = route.tab
      if (!route.workspace) {
        closeWorkspace()
        if (!route.global) await loadRecent()
        return
      }
      const field = route.byId ? 'id' : 'slug'
      if (store.workspace?.[field] !== route.workspace) {
        if (!await loadRecent()) throw new Error(recentError.value)
        const path = workspaceRecords.value.find(ws => ws[field] === route.workspace)?.path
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
      store.usageGroup = route.usageGroup
      store.usageDays = route.usageDays
    } catch (e) {
      toast(e.message, 'error')
      closeWorkspace()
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
      const closing = opensDetail(path, previous)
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
