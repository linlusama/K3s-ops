<script setup lang="ts">
import { useThemeStore } from '../../stores/theme'
import OpsSelect from './OpsSelect.vue'

const theme = useThemeStore()
const options = [
  { value: 'system', label: '跟随系统', icon: 'monitor' },
  { value: 'light', label: '浅色', icon: 'sun' },
  { value: 'dark', label: '深色', icon: 'moon' },
]
</script>

<template>
  <OpsSelect label="外观主题" :model-value="theme.preference" :options="options"
    icon-only @update:model-value="theme.setPreference" />
</template>
