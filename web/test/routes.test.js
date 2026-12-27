import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readRoute, routePath } from '../src/routes.js'

const workspace = { id: 'ws_0123456789abcdef', slug: 'studio', path: 'D:\\private\\project' }
const state = { session: { id: 'ses_123', mode: 'build' } }
const parse = path => readRoute(new URL(path, 'http://localhost'))

test('usage grouping survives reload and stays scoped to Usage', () => {
  const usage = { workspace, view: 'usage' }
  for (const usageGroup of ['models', 'sessions', 'runs']) {
    const url = routePath({ ...usage, usageGroup })
    assert.equal(parse(url).usageGroup, usageGroup)
  }
  assert.deepEqual(parse('/workspaces/studio/usage?group=runs&days=7'), parse('/workspaces/studio/usages?group=runs&days=7'))
  assert.equal(parse('/workspaces/studio/usage?group=other').usageGroup, 'models')
  assert.equal(routePath({ ...usage, view: 'board', usageGroup: 'runs' }), '/workspaces/studio/board')
})

test('Chat and Team URLs translate between display names and conversation IDs', () => {
  for (const [section, mode] of [['chat', 'build'], ['team', 'conclave']]) {
    const base = `/workspaces/studio/${section}`
    assert.equal(parse(base).mode, mode)
    const url = routePath({ workspace, view: 'chat', state: { session: { id: 'ses_123', mode } } })
    assert.equal(url, base + '/123')
    assert.equal(parse(url).mode, mode)
    assert.equal(parse(url).session, 'ses_123')
    assert.deepEqual(parse(base + '/ses_123'), parse(url))
  }
  assert.equal(parse(routePath({ workspace })).mode, '')
})

test('only conversation links carry a session ID; local paths never appear', () => {
  for (const view of ['chat', 'board', 'agents', 'usage', 'questions', 'config']) {
    const url = routePath({ workspace, view, state, configTab: 'profiles' })
    assert.ok(!url.includes('private') && !url.includes('build') && !url.includes('?'))
    const route = parse(url)
    assert.ok(url.startsWith('/workspaces/studio/'))
    assert.equal(route.workspace, workspace.slug)
    assert.equal(route.view, view)
    assert.equal(route.session, view === 'chat' ? state.session.id : '')
    if (view === 'config') assert.equal(route.tab, 'profiles')
  }
})

test('settings and home work without a project', () => {
  assert.equal(routePath({}, false), '/')
  for (const configTab of ['providers', 'profiles', 'mcp', 'search', 'server']) {
    const route = parse(routePath({ configTab }, true))
    assert.equal(route.global, true)
    assert.equal(route.tab, configTab)
  }
  assert.equal(parse('/settings/unknown').tab, 'profiles')
})

test('workspace-id bookmarks resolve; old query and mode names are ignored', () => {
  const old = parse(`/w/${workspace.id}/board`)
  assert.equal(old.byId, true)
  assert.equal(old.workspace, workspace.id)
  assert.equal(parse('/?workspace=D%3A%5Cprivate%5Cproject&view=chat&session=ses_123&mode=build').workspace, '')
  assert.equal(parse('/workspaces/studio/conclave/ses_123').mode, '')
  assert.equal(parse('/w/ws_123/team/ses_456').session, 'ses_456')
})

test('detail URLs encode only the selected task or question, including reserved characters', () => {
  const both = { workspace, state, openTaskId: 'А-42 #1', openQuestionId: 'user/a?b' }
  const board = routePath({ ...both, view: 'board' })
  const questions = routePath({ ...both, view: 'questions' })
  assert.equal(board, '/workspaces/studio/board/' + encodeURIComponent(both.openTaskId))
  assert.equal(questions, '/workspaces/studio/questions/user%2Fa%3Fb')
  assert.equal(parse(board).task, both.openTaskId)
  assert.equal(parse(board).question, '')
  assert.equal(parse(questions).question, both.openQuestionId)
  assert.equal(parse(questions).session, '')
  assert.equal(routePath({ ...both, view: 'usage' }), '/workspaces/studio/usage')
  assert.equal(routePath({ ...both, view: 'config', configTab: 'unknown' }), '/workspaces/studio/settings/profiles')
  assert.equal(routePath({ ...both, view: 'unknown' }), '/workspaces/studio')
})

test('workspace names round trip in Unicode and bare links open chat', () => {
  const url = routePath({ workspace: { slug: 'мой-проект' }, view: 'board' })
  assert.equal(parse(url).workspace, 'мой-проект')
  assert.equal(parse('/workspaces/studio').view, 'chat')
})

test('board filter and run selection survive a link and back navigation', () => {
  const base = { workspace, view: 'board', state }
  assert.equal(routePath(base), '/workspaces/studio/board')
  assert.equal(parse(routePath({ ...base, boardFilter: 'active' })).filter, '')
  const done = routePath({ ...base, boardFilter: 'done', boardRun: 'run_1' })
  assert.equal(done, '/workspaces/studio/board?filter=done&run=run_1')
  const route = parse(done)
  assert.equal(route.filter, 'done')
  assert.equal(route.run, 'run_1')
  assert.equal(parse('/workspaces/studio/board?filter=bogus&run=manual').filter, '')
  assert.equal(parse('/workspaces/studio/board?filter=bogus&run=manual').run, 'manual')
  assert.equal(routePath({ ...base, view: 'usage', boardFilter: 'done', boardRun: 'run_1' }), '/workspaces/studio/usage')
})
