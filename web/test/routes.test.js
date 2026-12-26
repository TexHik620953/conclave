import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readRoute, routePath } from '../src/routes.js'

const workspace = { id: 'ws_0123456789abcdef', slug: 'studio', path: 'D:\\private\\project' }
const state = { session: { id: 'ses_123', mode: 'build' } }
const parse = path => readRoute(new URL(path, 'http://localhost'))

test('chat and team links restore the correct conversation', () => {
  for (const mode of ['build', 'conclave']) {
    const url = routePath({ workspace, view: 'chat', state: { session: { id: 'ses_1', mode } } })
    assert.ok(!url.includes('ses_'))
    const route = parse(url)
    assert.equal(route.mode, mode)
    assert.equal(route.view, 'chat')
    assert.equal(route.session, 'ses_1')
  }
  assert.equal(parse('/workspaces/studio/chat/1').session, 'ses_1')
  assert.equal(parse('/workspaces/studio/team/ses_1').session, 'ses_1')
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

test('existing bookmarks still resolve', () => {
  const old = parse(`/w/${workspace.id}/board`)
  assert.equal(old.byId, true)
  assert.equal(old.workspace, workspace.id)
  const legacy = parse('/?workspace=D%3A%5Cprivate%5Cproject&view=chat&session=ses_123&mode=build')
  assert.equal(legacy.legacy, workspace.path)
  assert.equal(legacy.session, state.session.id)
  assert.equal(legacy.mode, 'build')
  assert.equal(parse('/workspaces/studio/conclave/ses_123').mode, 'conclave')
  assert.equal(parse('/w/ws_123/conclave/ses_456').session, 'ses_456')
  assert.equal(parse('/?workspace=demo&view=config&tab=profiles').tab, 'profiles')
})

test('Team has a canonical public address while the API keeps its existing mode', () => {
  const team = { workspace, view: 'chat', state: { session: { id: 'ses_123', mode: 'conclave' } } }
  assert.equal(routePath(team), '/workspaces/studio/team/123')
  assert.deepEqual(parse(routePath(team)), parse('/workspaces/studio/conclave/ses_123'))
  assert.equal(parse('/workspaces/studio/team').mode, 'conclave')
  assert.equal(parse('/workspaces/studio/chat').mode, 'build')
  assert.equal(parse(routePath({ workspace })).mode, '')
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
