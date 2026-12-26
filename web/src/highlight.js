import { ref } from 'vue'
import DOMPurify from 'dompurify'
import hljs from 'highlight.js/lib/core'

// Bumped whenever a grammar finishes loading so MarkdownMessage recomputes.
export const highlightReady = ref(0)

const loaders = {
  go: () => import('highlight.js/lib/languages/go'),
  json: () => import('highlight.js/lib/languages/json'),
  bash: () => import('highlight.js/lib/languages/bash'),
  typescript: () => import('highlight.js/lib/languages/typescript'),
  javascript: () => import('highlight.js/lib/languages/javascript'),
  python: () => import('highlight.js/lib/languages/python'),
  markdown: () => import('highlight.js/lib/languages/markdown'),
  yaml: () => import('highlight.js/lib/languages/yaml'),
  sql: () => import('highlight.js/lib/languages/sql'),
  css: () => import('highlight.js/lib/languages/css'),
  xml: () => import('highlight.js/lib/languages/xml'),
  rust: () => import('highlight.js/lib/languages/rust'),
  diff: () => import('highlight.js/lib/languages/diff'),
  c: () => import('highlight.js/lib/languages/c'),
  cpp: () => import('highlight.js/lib/languages/cpp'),
  java: () => import('highlight.js/lib/languages/java'),
  ruby: () => import('highlight.js/lib/languages/ruby'),
  php: () => import('highlight.js/lib/languages/php'),
  powershell: () => import('highlight.js/lib/languages/powershell'),
  dockerfile: () => import('highlight.js/lib/languages/dockerfile'),
  makefile: () => import('highlight.js/lib/languages/makefile'),
  ini: () => import('highlight.js/lib/languages/ini'),
}

const aliases = {
  golang: 'go', js: 'javascript', jsx: 'javascript', ts: 'typescript', tsx: 'typescript',
  sh: 'bash', shell: 'bash', zsh: 'bash', console: 'bash', py: 'python', md: 'markdown',
  yml: 'yaml', html: 'xml', svg: 'xml', rs: 'rust', postgres: 'sql', psql: 'sql',
  ps1: 'powershell', pwsh: 'powershell', docker: 'dockerfile', toml: 'ini',
}

const pending = new Map()

function normalize(language = '') {
  const key = String(language || '').trim().toLowerCase().split(/\s+/)[0]
  return aliases[key] || key
}

function escapeCode(code = '') {
  const el = document.createElement('code')
  el.textContent = code
  return el.innerHTML
}

function safeSpan(html) {
  return DOMPurify.sanitize(html, { ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'] })
}

export function ensureLanguage(language = '') {
  const name = normalize(language)
  if (!name || !Object.hasOwn(loaders, name)) return Promise.resolve(false)
  if (hljs.getLanguage(name)) return Promise.resolve(true)
  if (!pending.has(name)) {
    const promise = loaders[name]()
      .then(module => {
        hljs.registerLanguage(name, module.default)
        highlightReady.value++
        pending.delete(name)
        return true
      })
      .catch(() => {
        pending.delete(name)
        return false
      })
    pending.set(name, promise)
  }
  return pending.get(name)
}

export function highlight(code = '', language = '') {
  if (!code) return ''
  const name = normalize(language)
  if (name && hljs.getLanguage(name)) {
    try {
      return safeSpan(hljs.highlight(code, { language: name }).value)
    } catch {
      return escapeCode(code)
    }
  }
  if (name && Object.hasOwn(loaders, name)) {
    // Render readable escaped code immediately; recompute once the grammar arrives.
    void ensureLanguage(name)
    return escapeCode(code)
  }
  if (!name) {
    const registered = hljs.listLanguages()
    // Keep auto-detection limited to short blocks and grammars already loaded.
    if (registered.length && code.length <= 4000) {
      try {
        return safeSpan(hljs.highlightAuto(code, registered).value)
      } catch { /* fall through to readable plain text */ }
    }
  }
  return escapeCode(code)
}
