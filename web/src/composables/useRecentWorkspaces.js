import { ref } from 'vue'
import { api } from '../api'
import { store } from '../store'

// Recent workspace list shared by the workspace picker and the project
// switcher. Keeps the last successful list when a later request fails.
export function useRecentWorkspaces() {
  const workspaceRecords = ref([])
  const recentError = ref('')
  const recentLoading = ref(false)
  let recentVersion = 0
  let recentTimer = null

  async function loadRecent() {
    const version = ++recentVersion
    recentLoading.value = true
    try {
      const data = await api.workspaces()
      if (version !== recentVersion) return false
      recentError.value = ''
      workspaceRecords.value = data.workspaces || []
      store.workspaceNames = Object.fromEntries(workspaceRecords.value.map(w => [w.id || w.path, w.name]))
      return true
    } catch (e) {
      if (version === recentVersion) recentError.value = e.message
      return false
    } finally { if (version === recentVersion) recentLoading.value = false }
  }

  function scheduleReload(canReload) {
    if (!canReload() || recentTimer) return
    recentTimer = setTimeout(() => {
      recentTimer = null
      if (canReload()) loadRecent()
    }, 500)
  }

  function dispose() {
    clearTimeout(recentTimer)
    recentTimer = null
  }

  return { workspaceRecords, recentError, recentLoading, loadRecent, scheduleReload, dispose }
}
