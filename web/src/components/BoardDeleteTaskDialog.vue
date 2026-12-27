<script setup>
import AppDialog from './AppDialog.vue'

defineProps({
  open: Boolean,
  task: { type: Object, default: null },
})
const emit = defineEmits(['close', 'confirm'])
</script>

<template>
  <AppDialog :open="open" panel-class="confirm-dialog" title-id="delete-task-title" fallback-focus="#board-title" @close="emit('close')">
    <header class="modal-head">
      <div>
        <span class="modal-eyebrow">Delete task</span>
        <h3 id="delete-task-title">Delete {{ task?.id }}?</h3>
        <p>This removes the task, its attempts and its logs. The change cannot be undone.</p>
      </div>
    </header>
    <footer class="modal-footer">
      <span class="form-tip">Task files and commits remain in Git.</span>
      <div>
        <button type="button" class="btn ghost" @click="emit('close')">Cancel</button>
        <button type="button" class="btn danger" @click="emit('confirm')">Delete task</button>
      </div>
    </footer>
  </AppDialog>
</template>
