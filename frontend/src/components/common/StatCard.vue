<script setup lang="ts">
import { computed } from 'vue'

/** 数字卡：label + 大数字 + 说明。数值用比例数字（非 tabular）。 */
const props = withDefaults(
  defineProps<{ label: string; value: number | string; hint?: string; tone?: 'default' | 'ok' | 'warn' | 'danger' }>(),
  { tone: 'default' },
)
const toneCls = computed(() => `tone-${props.tone}`)
</script>

<template>
  <div class="panel stat">
    <div class="label">{{ label }}</div>
    <div class="value" :class="toneCls">{{ value }}</div>
    <div v-if="hint" class="hint">{{ hint }}</div>
  </div>
</template>

<style scoped>
.stat { padding: 14px 16px; }
.label { font-size: 13px; color: var(--text-2); }
.value { font-size: 28px; font-weight: 600; margin-top: 4px; line-height: 1.2; }
.hint { font-size: 12px; color: var(--text-2); margin-top: 4px; }
.tone-ok { color: var(--ok); }
.tone-warn { color: var(--warn); }
.tone-danger { color: var(--danger); }
</style>
