<script setup>
import AppDialog from './AppDialog.vue'
import { store } from '../store'
</script>

<template>
  <AppDialog :open="store.logsOpen" panel-class="logs-modal" title-id="server-logs-title" fallback-focus=".logs-link" @close="store.logsOpen = false">
    <header><div><h3 id="server-logs-title">Server logs</h3><p class="muted">In-memory log of API and agent requests</p></div><button class="modal-close" aria-label="Close server logs" @click="store.logsOpen = false">×</button></header>
    <pre class="logs-content">{{ store.logs.length ? store.logs.join('\n') : 'No log entries yet.' }}</pre>
    <footer><button class="btn ghost" @click="store.logsOpen = false">Close</button></footer>
  </AppDialog>
</template>
