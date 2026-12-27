import { ref } from 'vue'
import { api } from './api'
import { createPoller } from './polling'
import { readSignal, store, toast } from './store'

// Task execution logs are fetched once when the tab opens and polled only while
// the selected attempt is active. The shared poller handles hidden tabs,
// backoff and timer cleanup.
export function useTaskLogs({ task, attempt, active }) {
  const logs = ref([])
  let version = 0
  async function load() {
    const request = ++version
    const taskId = task()?.id
    const attemptId = attempt()
    if (!taskId || !attemptId) {
      logs.value = []
      return true
    }
    try {
      const data = await api.taskLogs(store.workspace.id, taskId, attemptId, { signal: readSignal() })
      if (request !== version || taskId !== task()?.id || attemptId !== attempt()) return false
      logs.value = data.logs || []
      return true
    } catch (e) {
      if (request === version && e?.name !== 'AbortError' && !document.hidden) toast(e.message, 'error')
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
    start() {
      if (!active() || document.hidden) { poller.stop(); return }
      poller.start(true)
    },
    stop() { version++; poller.stop() },
    reset() {
      version++
      logs.value = []
      poller.stop()
    },
  }
}
