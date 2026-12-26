<script setup>
import { ref } from 'vue'
import { AlertTriangle } from '@lucide/vue'
import AppDialog from './AppDialog.vue'
import { api } from '../api'
import { applyPayload, store, toast, conclaveAction } from '../store'

const visible = ref(false)
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const preview = ref(null)
const acceptUnverified = ref(false)

async function loadPreview() {
  loading.value = true
  error.value = ''
  try {
    const data = await api.conclavePreview(store.workspace.id, store.conclave?.run?.id)
    preview.value = data.preview
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
async function open() {
  preview.value = null
  acceptUnverified.value = false
  visible.value = true
  await loadPreview()
}
async function reverify() {
  busy.value = true
  error.value = ''
  try {
    await conclaveAction('reverify')
    await loadPreview()
  } finally {
    busy.value = false
  }
}
async function confirm() {
  const current = preview.value
  if (!current || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const data = await api.conclaveApply(store.workspace.id, {
      run_id: current.run_id,
      expected_target_sha: current.target_sha,
      expected_integration_sha: current.integration_sha,
      accept_unverified: acceptUnverified.value,
    })
    applyPayload(data, false)
    preview.value = data.preview || null
    toast('Changes applied to ' + (current.target_branch || 'target branch'))
    visible.value = false
  } catch (e) {
    error.value = e.message
    if (e.status === 409) await loadPreview()
  } finally {
    busy.value = false
  }
}
defineExpose({ open })
</script>

<template>
  <AppDialog :open="visible" panel-class="apply-dialog" title-id="apply-preview-title" fallback-focus=".model-btn" @close="visible = false">
    <header class="modal-head">
      <div>
        <span class="modal-eyebrow">Apply Team run</span>
        <h3 id="apply-preview-title">Review changes before applying</h3>
        <p>Merge the integration branch into the target branch with the exact SHA shown below.</p>
      </div>
      <button type="button" class="modal-close" aria-label="Close apply preview" @click="visible = false">×</button>
    </header>
    <div class="apply-body">
      <div v-if="loading" class="apply-note" role="status"><span class="spinner"></span> Loading preview…</div>
      <div v-if="error" class="task-alert" role="alert"><AlertTriangle/><div><b>Apply preview failed</b><p>{{ error }}</p></div></div>
      <template v-if="preview">
        <dl class="apply-summary">
          <div><dt>Target</dt><dd>{{ preview.target_branch || 'current branch' }} · <code>{{ (preview.target_sha || '').slice(0, 12) }}</code></dd></div>
          <div><dt>Integration</dt><dd>{{ preview.integration_branch }} · <code>{{ (preview.integration_sha || '').slice(0, 12) }}</code></dd></div>
          <div><dt>Verification</dt><dd><span :class="['verify-badge', preview.verification_status || 'none']">{{ preview.verification_status || 'not recorded' }}</span></dd></div>
          <div><dt>Application</dt><dd>{{ preview.application_status.replaceAll('_', ' ') }}<template v-if="preview.applied_sha"> · <code>{{ preview.applied_sha.slice(0, 8) }}</code></template></dd></div>
        </dl>
        <div v-if="preview.reason" :class="['apply-reason', { blocked: !preview.can_apply && !preview.already_applied }]">{{ preview.reason }}</div>
        <div v-for="warning in preview.warnings || []" :key="warning" class="apply-warning">{{ warning }}</div>
        <section v-if="preview.conflicts?.length" class="apply-section">
          <h4>Conflicts</h4>
          <ul class="apply-files conflicts"><li v-for="file in preview.conflicts" :key="file"><code>{{ file }}</code></li></ul>
        </section>
        <section v-if="preview.files?.length" class="apply-section">
          <h4>Files changed ({{ preview.files.length }})</h4>
          <ul class="apply-files"><li v-for="file in preview.files" :key="file"><code>{{ file }}</code></li></ul>
        </section>
        <section v-if="preview.verification" class="apply-section apply-evidence">
          <h4>Verification evidence</h4>
          <p v-if="preview.verification.requested_checks?.length"><b>Requested:</b> {{ preview.verification.requested_checks.join('; ') }}</p>
          <ul v-if="preview.verification.executed_checks?.length">
            <li v-for="(check, i) in preview.verification.executed_checks" :key="i"><code>{{ check.command }}</code> · exit {{ check.timed_out ? 'timeout' : check.exit_code }}</li>
          </ul>
          <p v-if="preview.verification.manual_evidence?.length"><b>Manual evidence:</b> {{ preview.verification.manual_evidence.join('; ') }}</p>
        </section>
        <section v-if="preview.diff" class="apply-section">
          <h4>Diff</h4>
          <pre class="apply-diff">{{ preview.diff }}</pre>
        </section>
      </template>
    </div>
    <footer class="modal-footer">
      <span class="form-tip">
        <template v-if="preview?.requires_unverified_confirmation && preview?.can_apply">
          <label class="apply-confirm"><input v-model="acceptUnverified" type="checkbox"/> Apply without passed deterministic checks</label>
        </template>
        <template v-else-if="preview?.already_applied">This run is already merged into the target branch.</template>
        <template v-else>Repeated apply is safe; user worktree changes are never overwritten.</template>
      </span>
      <div>
        <button v-if="preview?.needs_reverification" type="button" class="btn" :disabled="busy || loading" @click="reverify">{{ busy ? 'Verifying…' : 'Reverify merged result' }}</button>
        <button v-if="preview?.can_apply" type="button" class="btn primary" :disabled="busy || loading || (preview.requires_unverified_confirmation && !acceptUnverified)" @click="confirm">{{ busy ? 'Applying…' : 'Apply changes' }}</button>
        <button type="button" class="btn ghost" @click="visible = false">Close</button>
      </div>
    </footer>
  </AppDialog>
</template>
