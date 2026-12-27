<script setup>
import { nextTick, reactive, ref } from 'vue'
import { api } from '../api'
import { refreshBoard, readSignal, store, toast } from '../store'
import AppSelect from './AppSelect.vue'
import AppDialog from './AppDialog.vue'

const emit = defineEmits(['refresh-detail'])
const formOpen = ref(false)
const editing = ref(null)
const savingTask = ref(false)
const formError = ref('')
const titleInput = ref(null)
const form = reactive({ title: '', description: '', context: '', complexity: 3, priority: 3, component: '', labels: '', epic: '', acceptance: '', depends_on: '', write_scope: '', status: 'backlog', requirements: '', constraints: '', verification: '', out_of_scope: '', complexity_reason: '', kind: 'work', parent_id: '' })
const taskStatusOptions = [
  { value: 'backlog', label: 'Backlog — triage later' },
  { value: 'ready', label: 'Ready — available to AI queue' },
]
const taskKindOptions = [
  { value: 'work', label: 'Work — implementation' },
  { value: 'research', label: 'Research — read-only analysis' },
  { value: 'epic', label: 'Epic — container' },
]
function statusLabel(status = '') { return status.replaceAll('_', ' ') }

function openNew(status = 'backlog') {
  if (store.openTaskId) store.openTaskId = ''
  editing.value = null
  formError.value = ''
  Object.assign(form, { title: '', description: '', context: '', complexity: 3, priority: 3, component: '', labels: '', epic: '', acceptance: '', depends_on: '', write_scope: '', status, requirements: '', constraints: '', verification: '', out_of_scope: '', complexity_reason: '', kind: 'work', parent_id: '' })
  formOpen.value = true
  nextTick(() => titleInput.value?.focus())
}
async function openEdit(task) {
  let source = task
  if (!source?.id) return
  if (!Array.isArray(source.acceptance) || !('write_scope' in source)) {
    try {
      const data = await api.taskDetail(store.workspace.id, source.id, { signal: readSignal() })
      source = data.task || source
    } catch (e) {
      toast(e.message, 'error')
      return
    }
  }
  if (store.openTaskId) store.openTaskId = ''
  editing.value = source
  formError.value = ''
  Object.assign(form, {
    title: source.title, description: source.description, context: source.context,
    complexity: source.complexity, priority: source.priority,
    component: source.component || '', labels: (source.labels || []).join(', '), epic: source.epic || '',
    acceptance: (source.acceptance || []).join('\n'), depends_on: (source.depends_on || []).join(', '),
    write_scope: (source.write_scope || []).join(', '), status: source.status,
    requirements: (source.requirements || []).join('\n'), constraints: (source.constraints || []).join('\n'),
    verification: (source.verification || []).join('\n'), out_of_scope: (source.out_of_scope || []).join('\n'),
    complexity_reason: source.complexity_reason || '', kind: source.kind || 'work', parent_id: source.parent_id || '',
  })
  formOpen.value = true
  nextTick(() => titleInput.value?.focus())
}
async function save() {
  if (savingTask.value) return
  if (!form.title.trim()) {
    formError.value = 'Title is required.'
    titleInput.value?.focus()
    return
  }
  formError.value = ''
  const payload = {
    title: form.title, description: form.description, context: form.context,
    complexity: Number(form.complexity), priority: Number(form.priority),
    component: form.component, epic: form.epic, status: form.status,
    labels: form.labels.split(',').map(x => x.trim()).filter(Boolean),
    depends_on: form.depends_on.split(',').map(x => x.trim()).filter(Boolean),
    write_scope: form.write_scope.split(',').map(x => x.trim()).filter(Boolean),
    acceptance: form.acceptance.split('\n').map(x => x.trim()).filter(Boolean),
    requirements: form.requirements.split('\n').map(x => x.trim()).filter(Boolean),
    constraints: form.constraints.split('\n').map(x => x.trim()).filter(Boolean),
    verification: form.verification.split('\n').map(x => x.trim()).filter(Boolean),
    out_of_scope: form.out_of_scope.split('\n').map(x => x.trim()).filter(Boolean),
    complexity_reason: form.complexity_reason, kind: form.kind, parent_id: form.parent_id,
  }
  savingTask.value = true
  try {
    const updated = editing.value
      ? await api.updateTask(store.workspace.id, editing.value.id, payload, editing.value.revision)
      : await api.createTask(store.workspace.id, payload)
    formOpen.value = false
    await refreshBoard()
    emit('refresh-detail')
    toast(updated ? (editing.value ? 'Task updated' : 'Task created') : 'Task saved', 'success')
  } catch (e) {
    if (e.status === 409) {
      await refreshBoard().catch(() => {})
      emit('refresh-detail')
      toast('Task changed on the server. The board was refreshed; reopen the editor and try again.', 'error')
    } else {
      toast(e.message, 'error')
    }
  }
  finally { savingTask.value = false }
}
defineExpose({ openNew, openEdit })
</script>

<template>
    <AppDialog :open="formOpen" panel-class="wide task-modal" title-id="task-form-title" initial-focus="#task-title" fallback-focus="#board-title" @close="formOpen = false">
        <header class="modal-head">
          <div>
            <span class="modal-eyebrow">Board task</span>
            <h3 id="task-form-title">{{ editing ? 'Edit ' + editing.id : 'New task' }}</h3>
            <p>{{ editing ? 'Update task details and scope.' : 'Create a work item for the board or the AI queue.' }}</p>
          </div>
          <button class="modal-close" aria-label="Close task form" @click="formOpen = false">×</button>
        </header>

        <div class="task-form">
          <div class="form-column">
          <section class="form-section">
            <h4>Basics</h4>
            <label class="field full">
              <span>Title <em>*</em></span>
              <input id="task-title" ref="titleInput" v-model="form.title" required :class="{ invalid: formError }" :aria-invalid="!!formError" :aria-describedby="formError ? 'task-title-error' : undefined" autofocus placeholder="Short, actionable task title" @input="formError = ''" />
              <small v-if="formError" id="task-title-error" class="field-error" role="alert">{{ formError }}</small>
            </label>
            <label class="field full">
              <span>Description</span>
              <textarea v-model="form.description" rows="3" placeholder="What needs to be done?"></textarea>
            </label>
            <label class="field full">
              <span>Background / context</span>
              <textarea v-model="form.context" rows="3" placeholder="Why this task exists, links, relevant files and decisions…"></textarea>
            </label>
            <label class="field full">
              <span>Requirements</span>
              <textarea v-model="form.requirements" rows="3" placeholder="One requirement per line"></textarea>
            </label>
            <label class="field full">
              <span>Constraints</span>
              <textarea v-model="form.constraints" rows="2" placeholder="One constraint per line"></textarea>
            </label>
            <label class="field full">
              <span>Verification</span>
              <textarea v-model="form.verification" rows="2" placeholder="Commands or checks, one per line"></textarea>
            </label>
          </section>
          </div>

          <div class="form-column">
          <section class="form-section">
            <h4>Execution</h4>
            <div class="form-row">
              <div class="field">
                <span>Complexity <em>*</em></span>
                <div class="choice-row" role="group" aria-label="Complexity">
                  <button v-for="n in 5" :key="n" type="button" :aria-pressed="form.complexity === n" :class="{ active: form.complexity === n }" @click="form.complexity = n">{{ n }}</button>
                </div>
                <small>1 — trivial · 5 — expert. Determines which worker tier can take it.</small>
              </div>
              <div class="field">
                <span>Priority <em>*</em></span>
                <div class="choice-row priority-row" role="group" aria-label="Priority">
                  <button v-for="n in 5" :key="n" type="button" :aria-pressed="form.priority === n" :class="{ active: form.priority === n }" @click="form.priority = n">{{ n }}</button>
                </div>
                <small>5 runs first. Lower priority tasks age in the queue.</small>
              </div>
            </div>
            <div class="form-row">
              <label class="field">
                <span>Component</span>
                <input v-model="form.component" placeholder="backend, frontend, infra…" />
              </label>
              <label class="field">
                <span>Epic</span>
                <input v-model="form.epic" placeholder="Parent epic or initiative" />
              </label>
            </div>
            <div class="form-row">
              <div v-if="!editing" class="field">
                <span>Status</span>
                <AppSelect v-model="form.status" :options="taskStatusOptions" aria-label="Task status" />
              </div>
              <div v-else class="field">
                <span>Status</span>
                <span :class="['status-pill', form.status]">{{ statusLabel(form.status) }}</span>
              </div>
              <div class="field">
                <span>Kind</span>
                <AppSelect v-model="form.kind" :options="taskKindOptions" aria-label="Task kind" />
              </div>
            </div>
            <div class="form-row">
              <label class="field">
                <span>Depends on</span>
                <input v-model="form.depends_on" placeholder="CNC-1, CNC-2" />
              </label>
              <label class="field">
                <span>Parent task</span>
                <input v-model="form.parent_id" placeholder="CNC-1" />
              </label>
            </div>
          </section>

          <section class="form-section">
            <h4>Scope & acceptance</h4>
            <label class="field full">
              <span>Labels</span>
              <input v-model="form.labels" placeholder="go, backend, websocket" />
            </label>
            <label class="field full">
              <span>Write scope</span>
              <input v-model="form.write_scope" placeholder="internal/api, web/src, docs" />
              <small>Files or directories the worker can change. Use paths relative to the repository root.</small>
            </label>
            <label class="field full">
              <span>Acceptance criteria</span>
              <textarea v-model="form.acceptance" rows="3" placeholder="One criterion per line&#10;e.g. go test ./... passes&#10;e.g. reconnect works after sleep"></textarea>
            </label>
            <label class="field full">
              <span>Out of scope</span>
              <textarea v-model="form.out_of_scope" rows="2" placeholder="What this task must not touch"></textarea>
            </label>
            <label v-if="form.complexity >= 4" class="field full">
              <span>Complexity reason</span>
              <textarea v-model="form.complexity_reason" rows="2" placeholder="Why is this C4/C5? What makes it risky or cross-cutting?"></textarea>
            </label>
          </section>
          </div>
        </div>

        <footer class="modal-footer">
          <span class="form-tip">
            {{ editing ? 'Status changes use the task actions or drag-and-drop on the board.' : (form.status === 'ready' ? 'Task will be available to the AI queue immediately.' : 'Task will wait in Backlog until moved to Ready.') }}
          </span>
          <div>
            <button class="btn ghost" :disabled="savingTask" @click="formOpen = false">Cancel</button>
            <button class="btn primary" :disabled="savingTask" @click="save">{{ savingTask ? 'Saving…' : (editing ? 'Save changes' : 'Create task') }}</button>
          </div>
        </footer>
    </AppDialog>

</template>
