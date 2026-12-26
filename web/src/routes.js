const views = ['chat', 'board', 'agents', 'usage', 'questions', 'config']
const tabs = ['providers', 'profiles', 'mcp', 'search', 'server']

function decodeSegment(value) {
  try { return decodeURIComponent(value) } catch { return value }
}

export function readRoute(url) {
  const params = url.searchParams
  const [, root, id, section, detail] = url.pathname.split('/')
  const legacy = params.get('workspace')
  const view = legacy ? params.get('view') : section === 'settings' ? 'config' : section === 'conclave' ? 'chat' : section
  const tab = root === 'settings' ? id : detail
  return {
    legacy,
    workspace: root === 'workspaces' && id ? decodeSegment(id).toLowerCase() : root === 'w' ? id : '',
    byId: root === 'w',
    global: root === 'settings',
    view: views.includes(view) ? view : 'chat',
    tab: (root === 'settings' || view === 'config') && tabs.includes(tab) ? tab : 'providers',
    session: legacy ? params.get('session') : view === 'chat' && detail ? decodeSegment(detail) : '',
    mode: legacy ? params.get('mode') : section === 'conclave' ? 'conclave' : section === 'chat' && root === 'workspaces' ? 'build' : '',
  }
}

export function routePath({ workspace, view, configTab, state }, global) {
  if (global) return `/settings/${configTab}`
  if (!workspace) return '/'
  const base = `/workspaces/${encodeURIComponent(workspace.slug)}`
  if (view === 'config') return `${base}/settings/${configTab}`
  if (view === 'chat' && state?.session?.id) {
    const section = state.session.mode === 'conclave' ? 'conclave' : 'chat'
    return `${base}/${section}/${encodeURIComponent(state.session.id)}`
  }
  return `${base}/${view}`
}
