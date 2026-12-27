<script setup>
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { AlertTriangle } from '@lucide/vue'
import AppDialog from './AppDialog.vue'
import { api } from '../api'
import { applyPayload, store, toast, conclaveAction } from '../store'

const visible = ref(false)
const loading = ref(false)
const busy = ref(false)
const error = ref('')
const conflict = ref('')
const notice = ref(null)
const preview = ref(null)
const acceptUnverified = ref(false)
let revision = 0

function invalidatePreview() {
  revision++
  preview.value = null
  acceptUnverified.value = false
}
function close() {
  visible.value = false
  invalidatePreview()
}
watch([() => store.workspace?.id, () => store.conclave?.run?.id], close)
onBeforeUnmount(invalidatePreview)

async function focusNotice() {
  await nextTick()
  notice.value?.focus()
}

async function loadPreview() {
  invalidatePreview()
  const request = revision
  const runId = store.conclave?.run?.id
  loading.value = true
  error.value = ''
  try {
    const data = await api.conclavePreview(store.workspace.id, runId)
    if (request !== revision) return
    if (!runId || data.preview?.run_id !== runId) throw new Error('The preview does not match the current run.')
    preview.value = data.preview
  } catch (e) {
    if (request === revision) error.value = e.message
  } finally {
    if (request === revision) {
      loading.value = false
      if (conflict.value || error.value) await focusNotice()
    }
  }
}
async function open() {
  if (busy.value) return
  conflict.value = ''
  visible.value = true
  await loadPreview()
}
async function reverify() {
  if (busy.value || loading.value || !preview.value?.needs_reverification) return
  const request = revision
  busy.value = true
  error.value = ''
  conflict.value = ''
  try {
    const verified = await conclaveAction('reverify')
    if (request !== revision) return
    if (verified) await loadPreview()
    else {
      error.value = 'Verification could not finish. Retry verification before applying.'
      await focusNotice()
    }
  } finally {
    busy.value = false
  }
}
async function confirm() {
  const current = preview.value
  if (!current?.can_apply || busy.value || loading.value || current.run_id !== store.conclave?.run?.id) return
  if (current.requires_unverified_confirmation && !acceptUnverified.value) return
  const request = revision
  busy.value = true
  error.value = ''
  conflict.value = ''
  try {
    const data = await api.conclaveApply(store.workspace.id, {
      run_id: current.run_id,
      expected_target_sha: current.target_sha,
      expected_integration_sha: current.integration_sha,
      accept_unverified: acceptUnverified.value,
    })
    if (request !== revision) return
    applyPayload(data, false)
    toast('Changes applied to ' + (current.target_branch || 'target branch'), 'success')
    close()
  } catch (e) {
    if (request !== revision) return
    if (e.status === 409) {
      conflict.value = e.message
      await loadPreview()
    } else {
      error.value = e.message
      await focusNotice()
    }
  } finally {
    busy.value = false
  }
}
defineExpose({ open })
</script>

<template>
  <AppDialog :open="visible" panel-class="apply-dialog" title-id="apply-preview-title" fallback-focus=".model-btn" @close="close">
    <header class="modal-head">
      <div>
        <span class="modal-eyebrow">Apply Team run</span>
        <h3 id="apply-preview-title">Review changes before applying</h3>
        <p>Check the target branch, verification status and diff.</p>
      </div>
      <button type="button" class="modal-close" aria-label="Close apply preview" @click="close">×</button>
    </header>
    <div class="apply-body">
      <div v-if="loading" class="apply-note" role="status"><span class="spinner"></span> Loading preview…</div>
      <div v-if="conflict || error" ref="notice" class="task-alert" role="alert" tabindex="-1">
        <AlertTriangle/><div>
          <b>{{ conflict ? 'Changes were not applied' : (preview ? 'Action failed' : 'Preview unavailable') }}</b>
          <p v-if="conflict">{{ conflict }}</p>
          <p v-if="error">{{ error }}</p>
          <p v-if="conflict && preview">Review the updated preview before trying again.</p>
        </div>
      </div>
      <template v-if="preview">
        <dl class="apply-summary">
          <div><dt>Target</dt><dd>{{ preview.target_branch || 'current branch' }} · <code>{{ (preview.target_sha || '').slice(0, 12) }}</code></dd></div>
          <div><dt>Integration</dt><dd>{{ preview.integration_branch }} · <code>{{ (preview.integration_sha || '').slice(0, 12) }}</code></dd></div>
          <div><dt>Verification</dt><dd><span :class="['verify-state', preview.verification_status || 'none']">{{ preview.verification_status || 'not recorded' }}</span></dd></div>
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
          <pre class="apply-diff" tabindex="0" aria-label="Changes to apply">{{ preview.diff }}</pre>
        </section>
      </template>
    </div>
    <footer class="modal-footer">
      <span class="form-tip">
        <template v-if="preview?.requires_unverified_confirmation && preview?.can_apply">
          <label class="apply-confirm"><input v-model="acceptUnverified" :disabled="busy" type="checkbox"/> Apply without passed deterministic checks</label>
        </template>
        <template v-else-if="preview?.already_applied">This run is already merged into the target branch.</template>
        <template v-else-if="preview">Apply uses the target and integration commits shown above.</template>
      </span>
      <div>
        <button v-if="error && !preview" type="button" class="btn" :disabled="busy || loading" @click="loadPreview">Retry preview</button>
        <button v-if="preview?.needs_reverification" type="button" class="btn" :disabled="busy || loading || !!store.pendingTeamAction" @click="reverify">{{ busy ? 'Verifying…' : 'Reverify merged result' }}</button>
        <button v-if="preview?.can_apply" type="button" class="btn primary" :disabled="busy || loading || (preview.requires_unverified_confirmation && !acceptUnverified)" @click="confirm">{{ busy ? 'Applying…' : 'Apply changes' }}</button>
        <button type="button" class="btn ghost" @click="close">Close</button>
      </div>
    </footer>
  </AppDialog>
</template>
