import { ref } from 'vue'
import { api } from './api'
import { createPoller } from './polling'
import { readSignal, store, toast } from './store'

// Task execution logs are fetched once when the tab opens and polled only while
// the selected attempt is active. The shared poller handles hidden tabs,
// backoff and timer cleanup.
export function useTaskLogs({ task, attempt, active }) {
  const logs = ref([])
  async function load() {
    const taskId = task()?.id
    const attemptId = attempt()
    if (!taskId || !attemptId) {
      logs.value = []
      return true
    }
    try {
      logs.value = (await api.taskLogs(store.workspace.id, taskId, attemptId, { signal: readSignal() })).logs || []
      return true
    } catch (e) {
      if (e?.name !== 'AbortError' && !document.hidden) toast(e.message, 'error')
      return false
    }
  }
  const poller = createPoller({
    interval: 2000,
    run: () => load(),
    shouldRun: () => active() && !!task()?.id && !!attempt(),
  })
  return {
    logs,
    load,
    refresh() {
      if (!active()) return load()
      return poller.trigger()
    },
    start() {
      if (!active() || document.hidden) { poller.stop(); return }
      poller.start(false)
      poller.visibility()
    },
    stop() { poller.stop() },
    reset() {
      logs.value = []
      poller.stop()
    },
  }
}
