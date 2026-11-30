<script setup lang="ts">
import { useRoute } from 'vue-router'
import { computed } from 'vue'
import AppShell from './components/layout/AppShell.vue'
import { useThemeStore } from './stores/theme'

useThemeStore()
const route = useRoute()
const isPublic = computed(() => route.meta.public === true)
</script>

<template>
  <AppShell v-if="!isPublic" />
  <router-view v-else />
</template>
