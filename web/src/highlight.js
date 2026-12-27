import DOMPurify from 'dompurify'
import hljs from 'highlight.js/lib/core'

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
  ps1: 'powershell', pwsh: 'powershell', docker: 'dockerfile', toml: 'ini', patch: 'diff', vue: 'xml',
}

const pending = new Map()

function normalize(language = '') {
  const key = String(language || '').trim().toLowerCase().split(/\s+/)[0]
  return Object.hasOwn(aliases, key) ? aliases[key] : key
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

// Update only the block that requested a grammar. A log refresh can reuse
// the same element for another entry while the import is in flight.
export async function highlightElement(el, language) {
  const name = normalize(language)
  el.dataset.language = name
  const text = el.textContent
  if (!text || !await ensureLanguage(name)) return
  if (!el.isConnected || el.dataset.language !== name || el.textContent !== text) return
  try {
    el.innerHTML = safeSpan(hljs.highlight(text, { language: name }).value)
  } catch { /* The original text remains readable. */ }
}

export function vHighlight(el, { value, oldValue }) {
  const [text, lang] = value
  if (oldValue && text === oldValue[0] && lang === oldValue[1]) return
  el.textContent = text
  void highlightElement(el, lang)
}
