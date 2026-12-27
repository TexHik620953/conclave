const views = ['chat', 'board', 'agents', 'usage', 'questions', 'config']
const tabs = ['profiles', 'providers', 'mcp', 'search', 'server']
const boardFilters = ['active', 'attention', 'done', 'cancelled']
const tabName = value => tabs.includes(value) ? value : 'profiles'
const boardFilter = value => boardFilters.includes(value) ? value : ''
const usageGroup = value => ['sessions', 'runs'].includes(value) ? value : 'models'
const usageDays = value => ['1', '7', '30'].includes(value) ? value : ''

function decodeSegment(value) {
  try { return decodeURIComponent(value) } catch { return value }
}

const sessionPrefix = 'ses_'
function encodeSession(id = '') {
  return id.startsWith(sessionPrefix) ? id.slice(sessionPrefix.length) : id
}
function decodeSession(segment = '') {
  if (!segment) return ''
  return segment.startsWith(sessionPrefix) ? segment : sessionPrefix + segment
}

export function readRoute(url) {
  const params = url.searchParams
  const [, root, id, section, detail] = url.pathname.split('/')
  const team = section === 'team'
  const view = team ? 'chat' : section === 'settings' ? 'config' : section === 'usages' ? 'usage' : section
  const tab = root === 'settings' ? id : detail
  const item = detail ? decodeSegment(detail) : ''
  return {
    workspace: root === 'workspaces' && id ? decodeSegment(id).toLowerCase() : root === 'w' ? id : '',
    byId: root === 'w',
    global: root === 'settings',
    view: views.includes(view) ? view : 'chat',
    tab: root === 'settings' || view === 'config' ? tabName(tab) : 'profiles',
    session: view === 'chat' ? decodeSession(item) : '',
    mode: team ? 'conclave' : section === 'chat' && root === 'workspaces' ? 'build' : '',
    task: view === 'board' ? item : '',
    question: view === 'questions' ? item : '',
    filter: view === 'board' ? boardFilter(params.get('filter')) : '',
    run: view === 'board' ? (params.get('run') || '') : '',
    usageGroup: view === 'usage' ? usageGroup(params.get('group')) : 'models',
    usageDays: view === 'usage' ? usageDays(params.get('days')) : '',
  }
}

export function routePath({ workspace, view, configTab, state, openTaskId, openQuestionId, boardFilter: filter, boardRun: run, usageGroup: group, usageDays: days }, global) {
  if (global) return `/settings/${tabName(configTab)}`
  if (!workspace) return '/'
  const base = `/workspaces/${encodeURIComponent(workspace.slug)}`
  if (view === 'config') return `${base}/settings/${tabName(configTab)}`
  if (!views.includes(view)) return base
  const section = view === 'chat' && state?.session?.mode === 'conclave' ? 'team' : view
  const item = view === 'chat' ? encodeSession(state?.session?.id || '') : view === 'board' ? openTaskId : view === 'questions' ? openQuestionId : ''
  const params = new URLSearchParams()
  if (view === 'usage' && usageGroup(group) !== 'models') params.set('group', group)
  if (view === 'usage' && usageDays(days)) params.set('days', days)
  if (view === 'board') {
    const chosen = boardFilter(filter)
    if (chosen && chosen !== 'active') params.set('filter', chosen)
    if (run) params.set('run', run)
  }
  const query = params.toString() ? '?' + params.toString() : ''
  return `${base}/${section}${item ? '/' + encodeURIComponent(item) : ''}${query}`
}
