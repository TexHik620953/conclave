<script setup>
import { computed } from 'vue'
import { effortLabel } from '../configForm'
import AppSelect from './AppSelect.vue'

const value = defineModel()
const props = defineProps({ model: Object, retry: Boolean, label: String })
const options = computed(() => {
  const levels = ['low', 'medium', 'high', 'ultra'].map(value => ({ value, label: effortLabel(props.model, value) }))
  if (props.retry) levels.unshift({ value: '', label: 'Same effort' })
  return levels
})
</script>

<template>
  <AppSelect v-if="model?.effort" v-model="value" :options="options" :aria-label="label"/>
  <span v-else class="effort-unused" title="This model does not accept a reasoning effort setting.">Not used</span>
</template>
