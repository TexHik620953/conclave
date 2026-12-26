// Pure Board formatting/transition helpers shared by the board view, its
// dialogs and Node tests.

export function statusLabel(status = '') { return status.replaceAll('_', ' ') }

export function shortBranch(branch = '') { return branch.split('/').pop() || branch }

export function attemptLabel(count = 0) {
  if (!count) return 'No attempts yet'
  return count === 1 ? '1 attempt' : `${count} attempts`
}

export function formatTime(value) {
  if (!value) return ''
  return new Date(value).toLocaleString()
}

export function formatClock(value) {
  if (!value) return ''
  return new Date(value).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

export function taskTransitions(task) {
  return Array.isArray(task?.allowed_transitions) ? task.allowed_transitions : []
}

export function canDrop(task, key) {
  if (!task || key === 'in_progress') return false
  return taskTransitions(task).includes(key)
}

export function transitionLabel(task, target) {
  if (target === 'backlog') return 'Move to Backlog'
  if (target === 'ready') {
    if (task?.status === 'done' || task?.status === 'cancelled') return 'Reopen'
    if (task?.status === 'blocked') return 'Retry'
    if (task?.status === 'review') return 'Reject result'
    return 'Move to Ready'
  }
  if (target === 'blocked') return 'Block task'
  if (target === 'done') return task?.status === 'review' ? 'Approve result' : 'Mark Done'
  if (target === 'review') return 'Move to Review'
  if (target === 'needs_planning') return 'Needs Planning'
  if (target === 'cancelled') return 'Cancel task'
  return statusLabel(target)
}

export function primaryTarget(task, target) {
  if (!task) return false
  if (task.status === 'backlog' || task.status === 'blocked' || task.status === 'needs_planning') return target === 'ready'
  if (task.status === 'review') return target === 'done'
  return false
}
