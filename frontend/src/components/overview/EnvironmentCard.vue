<script setup lang="ts">
import type { EnvRow } from '../../api/types'
import StatusDot from '../common/StatusDot.vue'

/** 环境卡片（设计文档 §3.3 第四行）：test-b 业务健康 / test-a 空态 / 系统域。 */
defineProps<{ env: EnvRow }>()

function health(e: EnvRow): { sev: string; text: string } {
  const s = e.stats
  if (s.deployments.total === 0 && s.statefulsets.total === 0)
    return { sev: 'unknown', text: e.id === 'test-a' ? '空环境 · 非故障' : '暂无工作负载' }
  if (s.pods.attention > 0) return { sev: 'danger', text: `${s.pods.attention} 个异常 Pod` }
  const allReady = s.deployments.ready === s.deployments.total && s.statefulsets.ready === s.statefulsets.total
  return { sev: allReady ? 'ok' : 'warning', text: allReady ? '运行正常' : '部分副本未就绪' }
}
</script>

<template>
  <div class="panel env-card" :class="env.kind">
    <div class="head">
      <div>
        <span class="name">{{ env.name }}</span>
        <span class="kind">{{ env.kind === 'business' ? '业务' : env.kind === 'system' ? '系统' : '独立命名空间' }}</span>
        <span v-if="env.state === 'frozen'" class="kind frozen">❄ 已冻结</span>
      </div>
      <StatusDot :severity="health(env).sev" :label="health(env).text" />
    </div>
    <div class="desc text-2" :title="env.description">{{ env.description }}</div>
    <div v-if="env.owner" class="text-2 owner" :title="env.owner">负责人：{{env.owner}}</div>
    <div class="stats">
      <div class="s"><b>{{ env.stats.deployments.ready }}/{{ env.stats.deployments.total }}</b><span>Deployment</span></div>
      <div class="s"><b>{{ env.stats.statefulsets.ready }}/{{ env.stats.statefulsets.total }}</b><span>StatefulSet</span></div>
      <div class="s"><b :class="{ 'sev-danger': env.stats.pods.attention > 0 }">{{ env.stats.pods.attention }}</b><span>异常 Pod</span></div>
      <div class="s"><b>{{ env.stats.pods.total }}</b><span>Pod 总数</span></div>
    </div>
    <div class="ns mono text-2">命名空间：{{ env.namespaces.join('、') || '—' }}</div>
  </div>
</template>

<style scoped>
.env-card { padding: 14px 16px; display: flex; flex-direction: column; gap: 10px; }
.head { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
.name { font-weight: 600; font-size: 15px; }
.kind {
  margin-left: 8px;
  font-size: 11px;
  color: var(--text-2);
  border: 1px solid var(--border);
  padding: 0 6px;
  border-radius: 4px;
  line-height: 18px;
  vertical-align: 1px;
}
.desc { font-size: 12px; min-height: 18px;line-height:1.65;display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;overflow-wrap:anywhere; }
.owner{font-size:11px;overflow-wrap:anywhere}.name{overflow-wrap:anywhere}
.stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
.s { text-align: left; }
.s b { font-size: 18px; font-weight: 600; display: block; }
.s span { font-size: 11px; color: var(--text-2); }
.ns { font-size: 11px; }
</style>
