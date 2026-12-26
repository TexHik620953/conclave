import { createApp } from 'vue'
import App from './App.vue'
import '@fontsource-variable/inter'
import './tokens.css'
import './base.css'
import './style.css'
import './primitives.css'
import './features.css'

// Warm the variable font before first paint so headings do not reflow when it swaps in.
if (document.fonts) {
  document.fonts.load('400 16px "Inter Variable"', 'Workspaces \u041f\u0440\u043e\u0432\u0435\u0440\u043a\u0430')
  document.fonts.load('600 32px "Inter Variable"', 'Workspaces')
}
createApp(App).mount('#app')
