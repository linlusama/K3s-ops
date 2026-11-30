<script setup lang="ts">
import { computed } from 'vue'
import type { ResourceTriple } from '../../api/types'
import { fmtCores, fmtBytes, fmtTime, pct } from '../../utils/format'

/**
 * 双轨资源条（设计文档 §6.2）：申请量与实际使用并列显示，不混成一个百分比。
 * 规范（dataviz skill）：轨高 ≤24px、4px 圆角数据端/方形基线、未填充轨为同色浅阶、
 * 数值文字用文本色（不着系列色）、同一单位两行各自直标（无需图例）。
 */
const props = withDefaults(
  defineProps<{
    triple: ResourceTriple
    unit: 'cpu' | 'mem'
    compact?: boolean // 节点行内迷你模式
  }>(),
  { compact: false },
)

const cap = computed(() => (props.unit === 'cpu' ? props.triple.capacityMilli : props.triple.capacityBytes))
const req = computed(() => (props.unit === 'cpu' ? props.triple.requestedMilli : props.triple.requestedBytes))
const used = computed(() => (props.unit === 'cpu' ? props.triple.usedMilli : props.triple.usedBytes))
const fmt = (v: number) => (props.unit === 'cpu' ? fmtCores(v) : fmtBytes(v))

const reqPct = computed(() => Math.min(100, pct(req.value, cap.value) ?? 0))
const usedPct = computed(() => Math.min(100, pct(used.value, cap.value) ?? 0))
/** 使用率超过 80% 时数据端转警示色（meter 语义） */
const usedTone = computed(() => (usedPct.value >= 80 ? 'var(--danger)' : usedPct.value >= 60 ? 'var(--warn)' : 'var(--primary)'))
</script>

<template>
  <div class="dual" :class="{ compact, unbounded: cap <= 0 }">
    <div class="row">
      <span class="k">申请</span>
      <div v-if="cap > 0" class="meter" role="img" :aria-label="`申请 ${fmt(req)} / 容量 ${fmt(cap)}`">
        <div class="fill" :style="{ width: reqPct + '%' }"></div>
      </div>
      <span class="v mono">{{ fmt(req) }}</span>
    </div>
    <div class="row">
      <span class="k">使用</span>
      <div v-if="cap > 0" class="meter" role="img" :aria-label="`使用 ${fmt(used)} / 容量 ${fmt(cap)}${triple.usageKnown ? '' : '（未知）'}`">
        <div class="fill used" :style="{ width: (triple.usageKnown ? usedPct : 0) + '%', background: usedTone }"></div>
      </div>
      <span class="v mono">{{ triple.usageKnown ? fmt(used) : '未知' }}</span>
    </div>
    <div v-if="!compact" class="cap text-2">{{ cap > 0 ? `容量 ${fmt(cap)}` : '未设置容量基准' }}<template v-if="triple.sampledAt"> · 采样 {{ fmtTime(triple.sampledAt) }}</template></div>
  </div>
</template>

<style scoped>
.dual { display: flex; flex-direction: column; gap: 5px; min-width: 160px; }
.row { display: flex; align-items: center; gap: 8px; }
.k { font-size: 12px; color: var(--text-2); width: 26px; flex-shrink: 0; }
.meter {
  flex: 1;
  height: 14px;
  background: var(--primary-weak); /* 同色浅阶轨道：状态在整个条上可读 */
  border-radius: 4px;
  overflow: hidden;
}
.fill {
  height: 100%;
  background: var(--primary);
  border-radius: 0 4px 4px 0; /* 数据端 4px 圆角，基线端方形 */
  min-width: 2px;
  transition: width 0.3s ease;
}
.fill.used { opacity: 0.92; }
.v { width: 62px; text-align: right; color: var(--text-1); flex-shrink: 0; font-size: 12px; }
.cap { font-size: 12px; padding-left: 34px; }
.compact .meter { height: 8px; }
.compact .k { display: none; }
.compact { gap: 3px; min-width: 100px; }
.compact .v { width: 52px; font-size: 11px; }
</style>

<style scoped>
.unbounded .k{display:block}.unbounded .row{justify-content:space-between}.unbounded.compact .v{width:auto}.unbounded .cap{padding-left:0}
</style>
