import { ref } from 'vue'
import { canDrop } from '../boardFormat'

// Drag/drop state for Board cards. Calls move(task, status) only when the
// target status is allowed by the task's transitions; keeps click suppression
// for a short moment after a drop so the card click doesn't open details.
export function useBoardDrag({ move }) {
  const draggedTask = ref(null)
  const dragOverStatus = ref('')
  const suppressClick = ref(false)
  let suppressTimer = null

  function releaseClick() {
    clearTimeout(suppressTimer)
    suppressTimer = setTimeout(() => { suppressClick.value = false }, 180)
  }
  function dragStart(task, event) {
    draggedTask.value = task
    dragOverStatus.value = ''
    suppressClick.value = true
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'move'
      event.dataTransfer.setData('text/plain', task.id)
    }
  }
  function dragEnd() {
    draggedTask.value = null
    dragOverStatus.value = ''
    releaseClick()
  }
  function dragOver(status, event) {
    if (!canDrop(draggedTask.value, status)) {
      dragOverStatus.value = ''
      return
    }
    event.preventDefault()
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
    dragOverStatus.value = status
  }
  function drop(status, event) {
    event.preventDefault()
    const task = draggedTask.value
    dragOverStatus.value = ''
    draggedTask.value = null
    if (task && canDrop(task, status)) move(task, status)
    releaseClick()
  }
  function dispose() {
    clearTimeout(suppressTimer)
    suppressTimer = null
  }
  return { draggedTask, dragOverStatus, suppressClick, dragStart, dragEnd, dragOver, drop, dispose }
}
