<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import {
  ArrowDown, ArrowUp, ChartNoAxesColumn, CircleHelp, Cpu, Kanban, ListChecks, Minimize2, PencilLine, Plus,
} from '@lucide/vue'
import { openSession, store } from '../store'

const props = defineProps({
  modelValue: { type: String, default: '' },
  team: Boolean,
  planning: Boolean,
  switching: Boolean,
  contextLimit: { type: Number, default: 0 },
  contextUsed: { type: Number, default: 0 },
  canCompact: Boolean,
  startsNextRun: Boolean,
  atBottom: Boolean,
  unread: Boolean,
})
const emit = defineEmits(['update:modelValue', 'send', 'compact', 'set-planning', 'cancel', 'jump-bottom'])
const editor = ref(null)
const number = new Intl.NumberFormat('en-US')
const percent = computed(() => Math.min(100, Math.round(100 * props.contextUsed / (props.contextLimit || 1))))
const menuIndex = ref(0)
const menuClosedFor = ref('')
const showCommands = computed(() => /^\/[a-z]*$/i.test(props.modelValue) && menuClosedFor.value !== props.modelValue)
const commands = computed(() => [
  ['/models', props.team ? 'Open team settings' : 'Choose provider and model', Cpu],
  ['/board', 'Open project board', Kanban],
  ['/usage', 'Token usage by model', ChartNoAxesColumn],
  ['/new', props.team ? 'Start a new team session' : 'Start a new chat', Plus],
  ['/compact', 'Compact context', Minimize2],
  ['/help', 'Keyboard shortcuts', CircleHelp],
])
const filtered = computed(() => {
  const q = props.modelValue.slice(1).split(/\s/)[0].toLowerCase()
  return commands.value.filter(c => (!props.team || c[0] !== '/compact') && c[0].slice(1).startsWith(q))
})
const commandEls = ref({})
function setCommandRef(i, el) { if (el) commandEls.value[i] = el; else delete commandEls.value[i] }
function scrollCommandIntoView() {
  nextTick(() => commandEls.value[menuIndex.value]?.scrollIntoView({ block: 'nearest' }))
}
watch(() => props.modelValue, value => {
  if (menuClosedFor.value !== value) menuClosedFor.value = ''
  menuIndex.value = 0
})
watch(filtered, list => {
  if (menuIndex.value >= list.length) menuIndex.value = Math.max(0, list.length - 1)
  scrollCommandIntoView()
})
watch(menuIndex, scrollCommandIntoView)

function submit(value) {
  const text = (typeof value === 'string' ? value : props.modelValue).trim()
  if (!text || store.busy || store.compacting || props.switching) return
  if (commands.value.some(([name]) => name === text) && !(props.team && text === '/compact')) {
    emit('update:modelValue', '')
    if (text === '/compact') return emit('compact')
    window.dispatchEvent(new CustomEvent('conclave-command', { detail: text }))
    return
  }
  emit('update:modelValue', '')
  emit('send', text)
}
function moveCommand(step) {
  if (!filtered.value.length) return
  menuIndex.value = (menuIndex.value + step + filtered.value.length) % filtered.value.length
  scrollCommandIntoView()
}
function onKey(e) {
  if (e.isComposing || e.keyCode === 229) return
  if (showCommands.value && filtered.value.length) {
    if (e.key === 'ArrowDown') { e.preventDefault(); moveCommand(1); return }
    if (e.key === 'ArrowUp') { e.preventDefault(); moveCommand(-1); return }
    if (e.key === 'Home') { e.preventDefault(); menuIndex.value = 0; scrollCommandIntoView(); return }
    if (e.key === 'End') { e.preventDefault(); menuIndex.value = filtered.value.length - 1; scrollCommandIntoView(); return }
    if (e.key === 'Escape') { e.preventDefault(); menuClosedFor.value = props.modelValue; return }
    if (e.key === 'Tab' && !e.shiftKey) { e.preventDefault(); pickCommand(filtered.value[menuIndex.value], false); return }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault()
      pickCommand(filtered.value[menuIndex.value])
      return
    }
  }
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    submit()
  }
}
function pickCommand(c, run = true) {
  if (!c) return
  if (!run) {
    menuClosedFor.value = c[0]
    emit('update:modelValue', c[0])
    nextTick(() => editor.value?.focus())
    return
  }
  emit('update:modelValue', c[0])
  submit(c[0])
}
defineExpose({ focus: () => editor.value?.focus() })
</script>

<template>
  <div class="composer-wrap">
    <button v-if="!atBottom" class="jump-bottom" aria-label="Jump to latest message" @click="emit('jump-bottom')">
      <ArrowDown/><span>Latest</span><i v-if="unread"></i>
    </button>
    <div v-if="showCommands && filtered.length" class="command-menu" role="listbox" aria-label="Commands">
      <div class="command-menu-head"><span>Commands</span><kbd>Esc</kbd></div>
      <div class="command-menu-list">
        <button v-for="(c, ci) in filtered" :key="c[0]" :ref="el => setCommandRef(ci, el)" type="button" role="option"
          :aria-selected="ci === menuIndex" :class="{ active: ci === menuIndex }" @mouseenter="menuIndex = ci" @click="pickCommand(c)">
          <span class="command-icon"><component :is="c[2]"/></span>
          <span class="command-copy"><b>{{ c[0] }}</b><small>{{ c[1] }}</small></span>
          <kbd class="command-enter">Enter</kbd>
        </button>
      </div>
      <div class="command-menu-foot">
        <span><kbd>↑</kbd> <kbd>↓</kbd> navigate</span>
        <span><kbd>Tab</kbd> complete</span>
        <span><kbd>Enter</kbd> run</span>
      </div>
    </div>
    <div class="composer">
      <div v-if="team && store.state.session.source_session_id" class="permission-row">
        <button class="btn small ghost" :disabled="store.busy" @click="openSession(store.state.session.source_session_id, 'build')">Open source chat</button>
        <small v-if="!store.chat.length">Review this draft before sending it to the coordinator.</small>
      </div>
      <div v-if="!team" class="permission-row">
        <div class="permission-switch" role="group" aria-label="Chat permissions">
          <button :aria-pressed="!planning" :disabled="switching || store.busy" @click="emit('set-planning', false)"><PencilLine/>Act</button>
          <button :aria-pressed="planning" :disabled="switching || store.busy" @click="emit('set-planning', true)"><ListChecks/>Plan</button>
        </div>
        <small class="permission-hint"><i :class="['perm-dot', { plan: planning }]"></i>{{ planning ? 'Read-only · No file edits' : 'Can edit files and run commands' }}</small>
        <span class="composer-keys"><kbd>Enter</kbd> to send <i>·</i> <kbd>Shift</kbd> + <kbd>Enter</kbd> for a new line</span>
      </div>
      <textarea
        ref="editor"
        aria-label="Message"
        :value="modelValue"
        rows="1"
        :placeholder="startsNextRun ? 'Describe a goal for the next run…' : team ? 'Describe a goal for the team…' : planning ? 'Describe what you want to plan…' : 'Ask a question, describe a change, or type / for commands…'"
        @input="emit('update:modelValue', $event.target.value)"
        @keydown="onKey"
      ></textarea>
      <div class="composer-tools">
        <slot/>
        <button v-if="!store.busy" class="send-btn" :disabled="switching || store.compacting || !modelValue.trim()" @click="submit()" :title="startsNextRun ? 'Start next run (Enter)' : 'Send (Enter)'" :aria-label="startsNextRun ? 'Start next run' : 'Send'"><ArrowUp/></button>
        <button v-else class="send-btn stop-btn" :disabled="store.phase === 'Stopping…'" @click="emit('cancel')" title="Stop request" aria-label="Stop request">
          <span class="stop-glyph"></span>
        </button>
      </div>
    </div>
    <div class="composer-meta">
      <slot name="status"/>
      <span v-if="!team && contextLimit" class="context-meter" :class="{ high: percent >= 80 }" :title="`Last prompt size, including instructions and tools. Output shares this context window (${percent}% used).`">
        <meter :value="contextUsed" :max="contextLimit" aria-label="Context used"/>
        {{ number.format(contextUsed) }} / {{ number.format(contextLimit) }} context
      </span>
      <button v-if="!team && (canCompact || contextUsed > 0)" class="compact-btn" :class="{ busy: store.compacting }" :aria-busy="store.compacting" :disabled="store.busy || switching || store.compacting || !canCompact"
        :title="store.compacting ? 'Compacting context…' : !canCompact ? 'Compaction becomes available after at least 4 messages' : 'Compact context'" aria-label="Compact context" @click="emit('compact')">
        <span v-if="store.compacting" class="spinner compact-spinner"></span><Minimize2 v-else/><span>{{ store.compacting ? 'Compacting…' : 'Compact' }}</span>
      </button>
    </div>
  </div>
</template>
