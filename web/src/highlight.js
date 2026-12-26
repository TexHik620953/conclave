import { ref, shallowRef } from 'vue'
import DOMPurify from 'dompurify'

const engine = shallowRef(null)
// Bumped when the grammar bundle arrives so computed markup re-renders highlighted.
export const highlightReady = ref(false)
let loading

export function highlight(code = '', language = '') {
  const hljs = engine.value
  if (!hljs) {
    loading ??= import('highlight.js').then(module => {
      engine.value = module.default
      highlightReady.value = true
    }).catch(() => { loading = null })
  } else {
    try {
      const result = hljs.getLanguage(language)
        ? hljs.highlight(code, { language })
        : hljs.highlightAuto(code)
      return DOMPurify.sanitize(result.value, { ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'] })
    } catch { /* Show the original text if the grammar fails. */ }
  }
  const el = document.createElement('code')
  el.textContent = code
  return el.innerHTML
}
