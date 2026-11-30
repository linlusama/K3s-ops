<script setup lang="ts">
import OpsIcon from './OpsIcon.vue'
withDefaults(defineProps<{ title: string; desc?: string }>(), { desc: '' })
</script>

<template>
  <div class="empty">
    <div class="glyph"><OpsIcon name="box" :size="24" /></div>
    <div class="title">{{ title }}</div>
    <div v-if="desc" class="desc">{{ desc }}</div>
    <slot />
  </div>
</template>

<style scoped>
.empty {
  padding: 48px 24px;
  text-align: center;
  color: var(--text-2);
}
.glyph { display:grid;place-items:center;width:48px;height:48px;margin:auto;border:1px solid var(--border);border-radius:14px;background:var(--surface-subtle);color:var(--text-3); }
.title { margin-top: 12px; font-size: 15px; font-weight: 500; color: var(--text-1); }
.desc { margin-top: 6px; font-size: 13px; max-width: 460px; margin-left: auto; margin-right: auto; }
</style>
