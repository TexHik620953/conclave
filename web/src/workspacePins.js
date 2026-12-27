import { ref } from 'vue'
import { toast } from './store'

const key = 'conclave.pinnedWorkspaces'
export const pins = ref([])
try {
  const saved = JSON.parse(localStorage.getItem(key))
  if (Array.isArray(saved)) pins.value = saved
} catch { /* Storage is optional. */ }

export function pin(id) {
  pins.value = pins.value.includes(id) ? pins.value.filter(x => x !== id) : [...pins.value, id]
  try { localStorage.setItem(key, JSON.stringify(pins.value)) }
  catch { toast('Pins will only last until you reload this tab.') }
}
