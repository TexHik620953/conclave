// Position a top-layer popup without moving it out of the trigger's focus order.
export function placeMenu(list, trigger, alignEnd = false, maxHeight = 280) {
  const rect = trigger.getBoundingClientRect()
  const above = Math.floor(rect.top) - 16
  const below = innerHeight - Math.ceil(rect.bottom) - 16
  const up = below < Math.min(list.scrollHeight + 2, maxHeight) && above > below
  if (!alignEnd) list.style.minWidth = `${Math.min(Math.ceil(rect.width), innerWidth - 24)}px`
  list.style.maxHeight = `${Math.max(0, Math.min(maxHeight, up ? above : below))}px`
  const left = alignEnd ? rect.right - list.offsetWidth : rect.left
  list.style.left = `${Math.max(12, Math.min(Math.round(left), innerWidth - list.offsetWidth - 12))}px`
  list.style.top = up ? 'auto' : `${Math.ceil(rect.bottom) + 4}px`
  list.style.bottom = up ? `${innerHeight - Math.floor(rect.top) + 4}px` : 'auto'
}
