<script>
import { Marked } from 'marked'

// Replies and task reports can contain project markup. Keep it literal,
// including while a streaming response is still incomplete.
const escapeText = text => text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
const markdown = new Marked({
  breaks: true,
  renderer: {
    html: token => escapeText(token.raw),
    image: token => escapeText(token.raw),
  },
})

function standaloneLanguage(text) {
  if (text.startsWith('diff --git ') || /^--- [^\n]+\n\+\+\+ /.test(text)) return 'diff'
  if (/^\s*[\[{]/.test(text) && /[}\]]\s*$/.test(text)) {
    try { JSON.parse(text); return 'json' } catch { /* ordinary Markdown */ }
  }
  return ''
}

function action(label, name = label) {
  const button = document.createElement('button')
  button.type = 'button'
  button.textContent = label
  button.setAttribute('aria-label', name)
  return button
}

function copyButton(name, read) {
  const button = action('Copy', name)
  button.className = 'code-copy'
  let timer
  button.onclick = async () => {
    try {
      await navigator.clipboard.writeText(read())
      button.textContent = 'Copied'
    } catch { button.textContent = 'Copy failed' }
    button.setAttribute('aria-label', button.textContent)
    clearTimeout(timer)
    timer = setTimeout(() => {
      button.textContent = 'Copy'
      button.setAttribute('aria-label', name)
    }, 1800)
  }
  return button
}

function frame(el, title) {
  const wrap = document.createElement('div')
  wrap.className = 'code-block'
  const head = document.createElement('div')
  head.className = 'code-head'
  const label = document.createElement('span')
  label.className = 'code-lang'
  label.textContent = title
  head.append(label)
  el.replaceWith(wrap)
  wrap.append(head, el)
  return head
}
</script>

<script setup>
import { ref, watchPostEffect } from 'vue'
import DOMPurify from 'dompurify'
import { highlightElement } from '../highlight'

const props = defineProps({ text: String, streaming: Boolean, source: Boolean })
const root = ref(null)

function decorateCode(code) {
  const pre = code.parentElement
  const text = code.textContent
  const lang = [...code.classList].find(name => name.startsWith('language-'))?.slice(9) || (!props.streaming && standaloneLanguage(text))
  const head = frame(pre, lang || 'text')
  if (props.streaming) return
  const wrap = action('Wrap', 'Wrap code')
  wrap.setAttribute('aria-pressed', 'false')
  wrap.onclick = () => wrap.setAttribute('aria-pressed', pre.classList.toggle('wrapped'))
  if (text.split('\n', 25).length > 24) {
    const collapse = action('Collapse', 'Collapse code')
    collapse.setAttribute('aria-expanded', 'true')
    collapse.onclick = () => {
      pre.hidden = !pre.hidden
      wrap.disabled = pre.hidden
      collapse.textContent = pre.hidden ? 'Expand' : 'Collapse'
      collapse.setAttribute('aria-label', collapse.textContent + ' code')
      collapse.setAttribute('aria-expanded', !pre.hidden)
    }
    head.append(collapse)
  }
  head.append(wrap, copyButton('Copy code', () => text))
  if (lang) void highlightElement(code, lang)
}

watchPostEffect(() => {
  const el = root.value
  if (!el) return
  const text = props.text || ''
  if (props.source) {
    el.textContent = text
    return
  }
  const lang = !props.streaming && standaloneLanguage(text)
  if (lang) {
    const code = document.createElement('code')
    code.className = 'language-' + lang
    code.textContent = text
    const pre = document.createElement('pre')
    pre.append(code)
    el.replaceChildren(pre)
  } else {
    let fragment
    try {
      fragment = DOMPurify.sanitize(markdown.parse(text), { RETURN_DOM_FRAGMENT: true })
    } catch {
      el.textContent = text
      return
    }
    for (const link of fragment.querySelectorAll('a')) {
      if (/^https?:\/\//i.test(link.getAttribute('href'))) {
        link.target = '_blank'
        link.rel = 'noopener noreferrer'
      } else link.removeAttribute('href')
    }
    el.replaceChildren(fragment)
  }
  for (const code of el.querySelectorAll('pre > code')) decorateCode(code)
  if (!props.streaming) {
    for (const table of el.querySelectorAll('table')) {
      const head = frame(table, 'Table')
      head.append(copyButton('Copy table', () => Array.from(table.rows, row =>
        Array.from(row.cells, cell => cell.textContent.trim().replace(/\s+/g, ' ')).join('\t')).join('\n')))
    }
  }
})
</script>

<template>
  <div ref="root" class="markdown" :class="{ 'message-source': source }"></div>
</template>
