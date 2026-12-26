import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readRoute, routePath } from '../src/routes.js'

const workspace = { id: 'ws_0123456789abcdef', slug: 'studio', path: 'D:\\private\\project' }
const state = { session: { id: 'ses_123', mode: 'build' } }
const parse = path => readRoute(new URL(path, 'http://localhost'))

test('chat and team links restore the correct conversation', () => {
  for (const mode of ['build', 'conclave']) {
    const route = parse(routePath({ workspace, view: 'chat', state: { session: { id: 'ses_1', mode } } }))
    assert.equal(route.mode, mode)
    assert.equal(route.view, 'chat')
    assert.equal(route.session, 'ses_1')
  }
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
  assert.equal(parse('/settings/unknown').tab, 'providers')
})

test('existing bookmarks still resolve', () => {
  const old = parse(`/w/${workspace.id}/board`)
  assert.equal(old.byId, true)
  assert.equal(old.workspace, workspace.id)
  const legacy = parse('/?workspace=D%3A%5Cprivate%5Cproject&view=chat&session=ses_123&mode=build')
  assert.equal(legacy.legacy, workspace.path)
  assert.equal(legacy.session, state.session.id)
  assert.equal(legacy.mode, 'build')
})

test('workspace names round trip in Unicode and bare links open chat', () => {
  const url = routePath({ workspace: { slug: 'мой-проект' }, view: 'board' })
  assert.equal(parse(url).workspace, 'мой-проект')
  assert.equal(parse('/workspaces/studio').view, 'chat')
})
