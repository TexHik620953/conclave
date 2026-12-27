<script>
import { Marked } from 'marked'

// Task reports may contain literal HTML from a project. Show it as text
// and keep image references inert when opening a task.
const escapeText = text => text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
const taskMarkdown = new Marked({
  renderer: {
    html: token => escapeText(token.raw),
    image: token => escapeText(token.raw),
  },
})
</script>

<script setup>
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import { highlight, highlightReady } from '../highlight'

const props = defineProps({ text: String, streaming: Boolean, task: Boolean })
const root = ref(null)
const html = computed(() => {
  void highlightReady.value
  const renderer = props.task ? taskMarkdown : marked
  const dom = DOMPurify.sanitize(renderer.parse(props.text || ''), { RETURN_DOM: true })
  if (!props.streaming) {
    for (const el of dom.querySelectorAll('pre code')) {
      const lang = [...el.classList].find(name => name.startsWith('language-'))
      el.innerHTML = highlight(el.textContent, lang?.slice(9))
      el.classList.add('hljs')
    }
  }
  return DOMPurify.sanitize(dom.innerHTML)
})

function decorate() {
  const container = root.value
  if (!container) return
  for (const pre of container.querySelectorAll('pre')) {
    if (pre.parentElement?.classList.contains('code-block')) continue
    const code = pre.querySelector('code')
    const langClass = code ? [...code.classList].find(name => name.startsWith('language-')) : ''
    const wrap = document.createElement('div')
    wrap.className = 'code-block'
    const head = document.createElement('div')
    head.className = 'code-head'
    const label = document.createElement('span')
    label.className = 'code-lang'
    label.textContent = langClass ? langClass.slice(9) : 'code'
    const button = document.createElement('button')
    button.type = 'button'
    button.className = 'code-copy'
    button.setAttribute('aria-label', 'Copy code')
    button.textContent = 'Copy'
    head.append(label, button)
    pre.replaceWith(wrap)
    wrap.append(head, pre)
  }
  for (const link of container.querySelectorAll('a[href]')) {
    const href = link.getAttribute('href') || ''
    if (/^https?:\/\//i.test(href)) {
      link.target = '_blank'
      link.rel = 'noopener noreferrer'
    }
  }
}

watch(html, async () => {
  await nextTick()
  decorate()
})
onMounted(decorate)

async function onClick(event) {
  const button = event.target.closest('.code-copy')
  if (!button) return
  const code = button.closest('.code-block')?.querySelector('pre code')
  if (!code) return
  try {
    await navigator.clipboard.writeText(code.textContent || '')
    button.textContent = 'Copied'
    button.classList.add('copied')
    setTimeout(() => {
      if (!button.isConnected) return
      button.textContent = 'Copy'
      button.classList.remove('copied')
    }, 1600)
  } catch {
    button.textContent = 'Copy failed'
    setTimeout(() => { if (button.isConnected) button.textContent = 'Copy' }, 1600)
  }
}
</script>

<template>
  <div ref="root" class="markdown" @click="onClick" v-html="html"></div>
</template>
