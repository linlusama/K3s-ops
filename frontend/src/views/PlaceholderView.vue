<script setup lang="ts">
import { useRoute } from 'vue-router'
import { computed } from 'vue'
import EmptyState from '../components/common/EmptyState.vue'

const route = useRoute()
const title = computed(() => (route.meta.title as string) ?? '即将上线')
const desc = computed(() => (route.meta.desc as string) ?? '')
</script>

<template>
  <div class="page-container">
    <h2 class="title">{{ title }}</h2>
    <div class="panel" style="margin-top: 14px">
      <EmptyState title="即将上线" :desc="desc" />
    </div>
  </div>
</template>

<style scoped>
.title { font-size: 20px; margin: 0; }
</style>
