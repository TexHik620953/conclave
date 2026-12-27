<script setup>
import { inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api'
import { toast } from '../store'

const props = defineProps({ status: Object })
const { ask, update, refresh } = inject('settings')
const pending = ref(props.status.pending)
const error = ref(props.status.error)
const url = ref('')
let timer
let disposed = false

async function poll() {
  try {
    const state = await api.openaiLoginStatus()
    if (disposed) return
    if (state.pending) { timer = setTimeout(poll, 1500); return }
    pending.value = false
    url.value = ''
    error.value = state.error
    await refresh()
    if (state.authenticated && !error.value) toast(state.plan_usage ? 'Signed in with ChatGPT' : 'ChatGPT plan usage was not granted')
  } catch (e) {
    pending.value = false
    error.value = e.message
  }
}
async function login() {
  if (pending.value) return
  pending.value = true
  error.value = url.value = ''
  try {
    const data = await api.openaiLogin()
    if (disposed) return
    url.value = data.auth_url
    timer = setTimeout(poll, 1500)
  } catch (e) {
    pending.value = false
    error.value = e.message
  }
}
async function logout() {
  if (!await ask('Sign out of ChatGPT?', 'All projects that use this account will need to sign in again.', 'Sign out')) return
  error.value = ''
  await update(api.openaiLogout, 'Signed out of ChatGPT')
}
onMounted(() => { if (pending.value) poll() })
onBeforeUnmount(() => { disposed = true; clearTimeout(timer) })
</script>

<template>
  <div class="openai-auth-card">
    <p v-if="status.authenticated">Signed in as <b>{{ status.email || status.subject || 'ChatGPT account' }}</b>.
      <span v-if="status.plan_usage">Plan usage enabled.</span>
      <span v-else class="chain-external">Sign in again to allow plan usage.</span>
    </p>
    <p v-else>Use an eligible ChatGPT plan without an API key.</p>
    <div class="editor-actions">
      <button class="btn small" :disabled="pending" @click="login">{{ pending ? 'Waiting for browser…' : status.authenticated ? 'Sign in again' : 'Sign in with ChatGPT' }}</button>
      <a v-if="pending && url" :href="url" target="_blank" rel="noreferrer" class="btn small ghost">Open sign-in page</a>
      <button v-if="status.authenticated" class="btn small ghost danger" :disabled="pending" @click="logout">Sign out</button>
    </div>
    <p v-if="error" role="alert" class="error-text">{{ error }}</p>
  </div>
</template>
