<script setup lang="ts">
import { computed } from 'vue'
import type { ComponentStatus } from '../../api/types'
import StatusDot from '../common/StatusDot.vue'

/** 集群健康条（设计文档 §3.3 第一行）：7 个组件状态点，灰=未知。 */
const props = defineProps<{ components: ComponentStatus[] }>()

const names: Record<string, string> = {
  api: 'API',
  etcd: 'etcd',
  traefik: 'Traefik',
  dns: 'DNS',
  metrics: '指标',
  storage: '存储',
  nodes: '节点',
}
const items = computed(() =>
  props.components.map((c) => ({
    ...c,
    label: names[c.key] ?? c.key,
    sev: c.status === 'healthy' ? 'ok' : c.status,
  })),
)
</script>

<template>
  <div class="healthbar">
    <div v-for="c in items" :key="c.key" class="cell" :title="`${c.label}：${c.detail}`">
      <StatusDot :severity="c.sev" :label="c.label" />
      <span class="detail text-2">{{ c.detail }}</span>
    </div>
  </div>
</template>

<style scoped>
.healthbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 24px;
  padding: 12px 16px;
}
.cell { display: flex; align-items: center; gap: 8px; }
.detail { font-size: 12px; white-space: nowrap; }
</style>
