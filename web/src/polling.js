// Shared visibility-aware polling with exponential backoff and one deferred
// run. Views keep event-driven refreshes as the primary path and polling only
// as a fallback for active resources.
export function createPoller({
  run,
  interval = 2000,
  maxBackoff = 30000,
  shouldRun = () => true,
  hidden = () => typeof document !== 'undefined' && document.hidden,
}) {
  let timer = null
  let stopped = true
  let failures = 0
  let inFlight = null
  let pending = false

  const clear = () => {
    if (timer) { clearTimeout(timer); timer = null }
  }
  const delay = () => Math.min(interval * 2 ** Math.min(failures, 4), maxBackoff)
  const eligible = () => !stopped && !hidden() && shouldRun()
  const schedule = (ms = delay()) => {
    clear()
    if (!eligible()) return
    timer = setTimeout(async () => {
      timer = null
      await tick()
    }, ms)
  }
  const tick = async () => {
    if (!eligible()) return false
    if (inFlight) { pending = true; return inFlight }
    inFlight = (async () => {
      let ok = false
      try { ok = (await run()) !== false } catch { ok = false }
      if (ok) failures = 0
      else failures++
      return ok
    })()
    try {
      const ok = await inFlight
      if (!eligible()) return ok
      if (pending) {
        pending = false
        schedule(0)
      } else {
        schedule(ok ? interval : delay())
      }
      return ok
    } finally {
      inFlight = null
    }
  }
  const trigger = () => {
    if (!eligible()) return Promise.resolve(false)
    clear()
    return tick()
  }
  return {
    start(immediate = false) {
      if (!stopped) return
      stopped = false
      if (immediate) tick()
      else schedule(0)
    },
    stop() {
      stopped = true
      pending = false
      clear()
    },
    trigger,
    visibility() {
      if (hidden()) { clear(); return }
      if (!stopped) { failures = 0; trigger() }
    },
  }
}
