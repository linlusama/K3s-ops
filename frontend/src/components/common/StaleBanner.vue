<script setup lang="ts">
defineProps<{ message: string }>()
</script>

<template>
  <div class="stale-banner">⚠ {{ message }}</div>
</template>

<style scoped>
.stale-banner {
  background: var(--warn-weak);
  color: var(--warn);
  border: 1px solid var(--warn-border);
  border-radius: var(--radius);
  padding: 8px 14px;
  font-size: 13px;
  margin-bottom: 16px;
}
</style>
