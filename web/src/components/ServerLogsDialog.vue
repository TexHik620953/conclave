<script setup>
import AppDialog from './AppDialog.vue'
import { store } from '../store'
</script>

<template>
  <AppDialog :open="store.logsOpen" panel-class="logs-modal" title-id="server-logs-title" fallback-focus=".logs-link" @close="store.logsOpen = false">
    <header class="modal-head"><div><h3 id="server-logs-title">Server logs</h3><p class="muted">API and agent requests since the server started</p></div><button class="modal-close" aria-label="Close server logs" @click="store.logsOpen = false">×</button></header>
    <pre class="logs-content" tabindex="0" aria-label="Log entries">{{ store.logs.length ? store.logs.join('\n') : 'No log entries yet.' }}</pre>
    <footer><button class="btn ghost" @click="store.logsOpen = false">Close</button></footer>
  </AppDialog>
</template>
