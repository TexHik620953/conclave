import { api, store, runtime, readSignal, queueJob } from './core.js'

export function scheduleBoardRefresh(immediate = false) {
  if (!store.workspace) return Promise.resolve()
  const requestVersion = ++runtime.boardVersion
  return queueJob('board', async version => {
    const wsId = store.workspace?.id
    if (!wsId) return
    try {
      const data = await api.board(wsId, { signal: readSignal() })
      if (version !== runtime.workspaceVersion || store.workspace?.id !== wsId || requestVersion !== runtime.boardVersion) return
      store.stale.board = false
      data.tasks = data.tasks || []
      store.board = data
    } catch (e) {
      if (version === runtime.workspaceVersion && e?.name !== 'AbortError') store.stale.board = true
    }
  }, { immediate, delay: 150 })
}

export function refreshBoard() {
  return scheduleBoardRefresh(true)
}
