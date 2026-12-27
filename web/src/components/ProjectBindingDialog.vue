<script setup>
import { GitBranch } from '@lucide/vue'
import AppDialog from './AppDialog.vue'
import { bindProject, store } from '../store'

defineProps({
  projectBinding: { type: Object, default: null },
})
function linkWorkspaceProject(projectId) { bindProject(projectId, false) }
function createWorkspaceProject() { bindProject('', true) }
</script>

<template>
  <AppDialog :open="store.projectBindingOpen" panel-class="binding-dialog" title-id="project-binding-title" fallback-focus=".project-binding-banner .btn" @close="store.projectBindingOpen = false">
    <header class="modal-head">
      <div>
        <span class="modal-eyebrow">Workspace moved or copied</span>
        <h3 id="project-binding-title">Link this folder to existing project data</h3>
        <p>Existing projects are never linked automatically. Choose the history that belongs to <code>{{ store.workspace.path }}</code>, or create a fresh project.</p>
      </div>
      <button type="button" class="modal-close" aria-label="Close project linking" @click="store.projectBindingOpen = false">×</button>
    </header>
    <div class="binding-body">
      <div v-if="!projectBinding?.candidates?.length" class="binding-empty">
        No stored projects were found in this database. You can start a new local project for this folder.
      </div>
      <article v-for="candidate in projectBinding?.candidates || []" :key="candidate.id" class="binding-candidate">
        <div class="binding-candidate-head">
          <div>
            <b>{{ candidate.name }}</b>
            <code>{{ candidate.key }}</code>
            <code class="binding-id">{{ candidate.id }}</code>
            <span class="binding-count">{{ candidate.task_count }} {{ candidate.task_count === 1 ? 'task' : 'tasks' }}</span>
          </div>
          <button class="btn primary" :disabled="store.projectBindingBusy" @click="linkWorkspaceProject(candidate.id)">
            {{ store.projectBindingBusy ? 'Linking…' : 'Link this folder' }}
          </button>
        </div>
        <dl>
          <div><dt>Current stored root</dt><dd><code>{{ candidate.root }}</code></dd></div>
          <div v-if="candidate.paths?.length > 1"><dt>Known paths</dt><dd><code v-for="path in candidate.paths" :key="path" class="binding-path">{{ path }}</code></dd></div>
          <div v-if="candidate.origins?.length"><dt><GitBranch/> Origins</dt><dd><code v-for="origin in candidate.origins" :key="origin" class="binding-path">{{ origin }}</code></dd></div>
          <div v-if="candidate.last_used_at"><dt>Last activity</dt><dd>{{ new Date(candidate.last_used_at).toLocaleString() }}</dd></div>
        </dl>
      </article>
    </div>
    <footer class="modal-footer">
      <span class="form-tip">Linking changes only the folder association; it keeps the project ID and all task history. Queues stay stopped until you start them.</span>
      <div>
        <button type="button" class="btn" :disabled="store.projectBindingBusy" @click="createWorkspaceProject">Start a new project here</button>
        <button type="button" class="btn ghost" @click="store.projectBindingOpen = false">Cancel</button>
      </div>
    </footer>
  </AppDialog>
</template>
