const views = ['chat', 'board', 'agents', 'usage', 'questions', 'config']
const tabs = ['profiles', 'providers', 'mcp', 'search', 'server']
const tabName = value => tabs.includes(value) ? value : 'profiles'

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
  const legacy = params.get('workspace')
  const part = legacy ? params.get('view') : section
  const team = part === 'team' || part === 'conclave'
  const view = team ? 'chat' : part === 'settings' ? 'config' : part
  const tab = legacy ? params.get('tab') : root === 'settings' ? id : detail
  const item = detail ? decodeSegment(detail) : ''
  return {
    legacy,
    workspace: root === 'workspaces' && id ? decodeSegment(id).toLowerCase() : root === 'w' ? id : '',
    byId: root === 'w',
    global: root === 'settings',
    view: views.includes(view) ? view : 'chat',
    tab: root === 'settings' || view === 'config' ? tabName(tab) : 'profiles',
    session: legacy ? params.get('session') || '' : view === 'chat' ? decodeSession(item) : '',
    mode: team ? 'conclave' : legacy ? params.get('mode') || '' : section === 'chat' && root === 'workspaces' ? 'build' : '',
    task: view === 'board' ? item : '',
    question: view === 'questions' ? item : '',
  }
}

export function routePath({ workspace, view, configTab, state, openTaskId, openQuestionId }, global) {
  if (global) return `/settings/${tabName(configTab)}`
  if (!workspace) return '/'
  const base = `/workspaces/${encodeURIComponent(workspace.slug)}`
  if (view === 'config') return `${base}/settings/${tabName(configTab)}`
  if (!views.includes(view)) return base
  const section = view === 'chat' && state?.session?.mode === 'conclave' ? 'team' : view
  const item = view === 'chat' ? encodeSession(state?.session?.id || '') : view === 'board' ? openTaskId : view === 'questions' ? openQuestionId : ''
  return `${base}/${section}${item ? '/' + encodeURIComponent(item) : ''}`
}
