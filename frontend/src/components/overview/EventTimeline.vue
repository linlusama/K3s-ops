<script setup lang="ts">
import { computed, ref } from 'vue'
import type { TimelineHour } from '../../api/types'
import { fmtDateTime } from '../../utils/format'
import { hourLabel } from '../../utils/chartData'
const props = defineProps<{ buckets: TimelineHour[] }>()
const selected = ref('')
const hovered = ref('')
const totals = computed(() => props.buckets.reduce((s, b) => ({ warning: s.warning + b.warning, normal: s.normal + b.normal }), { warning: 0, normal: 0 }))
const maximum = computed(() => Math.max(1, ...props.buckets.map(b => b.warning + b.normal)))
const active = computed(() => props.buckets.find(b => b.hourStart === (hovered.value || selected.value)) ?? props.buckets.at(-1))
const count = (v: number) => v.toLocaleString('zh-CN')
function describe(b: TimelineHour) { return `${fmtDateTime(b.hourStart)}，警告 ${b.warning}，常规 ${b.normal}` }
</script>

<template>
  <section class="event-chart" aria-label="集群事件统计">
    <div class="event-stats">
      <div class="event-total"><span>事件总数</span><strong>{{ count(totals.warning + totals.normal) }}<small>次</small></strong></div>
      <div><span><i class="dot warning"></i>警告</span><strong :class="{ amber: totals.warning }">{{ count(totals.warning) }}</strong></div>
      <div><span><i class="dot normal"></i>常规</span><strong>{{ count(totals.normal) }}</strong></div>
      <span class="interval">每小时统计</span>
    </div>
    <template v-if="buckets.length">
      <div class="distribution" @mouseleave="hovered = ''">
        <div class="grid-lines" aria-hidden="true"><i></i><i></i><i></i></div>
        <button v-for="(b, i) in buckets" :key="b.hourStart" class="hour-column" :class="{ selected: active?.hourStart === b.hourStart }" :aria-label="describe(b)" :aria-pressed="selected === b.hourStart" @mouseenter="hovered = b.hourStart" @focus="selected = b.hourStart" @click="selected = b.hourStart">
          <span class="hour-track">
            <span class="event-bar" :style="{ height: ((b.warning + b.normal) / maximum) * 100 + '%' }">
              <span v-if="b.warning" class="warning-part" :style="{ flex: b.warning }"></span>
              <span v-if="b.normal" class="normal-part" :style="{ flex: b.normal }"></span>
            </span>
            <i v-if="b.warning" class="warning-indicator" :style="{ bottom: `calc(${((b.warning + b.normal) / maximum) * 100}% + 5px)` }"></i>
          </span>
          <span class="hour-label" :class="{ minor: i % 3 !== 0 && i !== buckets.length - 1 }">{{ hourLabel(b.hourStart).slice(0, 2) }}</span>
        </button>
      </div>
      <div class="event-readout" aria-live="polite"><span>{{ active ? fmtDateTime(active.hourStart) : '—' }} <span class="muted">起 1 小时</span></span><span><i class="dot warning"></i>警告 <b>{{ active?.warning ?? 0 }}</b><i class="dot normal"></i>常规 <b>{{ active?.normal ?? 0 }}</b></span></div>
      <p class="event-help">{{ totals.normal + totals.warning ? '悬停或点选时段查看数量' : '当前时间范围内没有事件' }}<span>统计单位：事件次数</span></p>
    </template>
    <p v-else class="event-empty">暂无事件数据</p>
  </section>
</template>

<style scoped>
.event-chart{padding:22px 22px 15px;min-width:0}
.event-stats{display:flex;align-items:flex-start;gap:30px;margin-bottom:22px}
.event-stats>div>span{display:flex;align-items:center;gap:6px;font-size:11px;color:var(--text-2)}
.event-stats strong{display:block;font-size:23px;line-height:1.3;font-weight:550;letter-spacing:-.6px;font-variant-numeric:tabular-nums;margin-top:7px}
.event-total{padding-right:28px;border-right:1px solid var(--border)}.event-total strong{font-size:29px;line-height:1.15}.event-total small{font-size:11px;font-weight:400;color:var(--text-2);margin-left:7px;letter-spacing:0}.event-stats strong.amber{color:var(--warn)}
.dot{display:inline-block;width:6px;height:6px;border-radius:50%;flex-shrink:0}.dot.warning{background:var(--chart-warn)}.dot.normal{background:var(--chart-capacity)}.interval{margin-left:auto;font-size:10px;color:var(--text-2);white-space:nowrap;padding-top:2px}
.distribution{display:flex;height:114px;gap:3px;position:relative}.grid-lines{position:absolute;inset:0 0 22px;display:flex;flex-direction:column;justify-content:space-between;pointer-events:none}.grid-lines i{border-top:1px dashed var(--border)}.grid-lines i:last-child{border-top-style:solid}
.hour-column{flex:1;min-width:0;border:0;padding:0 1px;background:transparent;display:flex;flex-direction:column;align-items:center;position:relative;color:var(--text-2);border-radius:5px;cursor:crosshair}.hour-track{position:relative;display:flex;align-items:flex-end;justify-content:center;width:100%;height:92px;border-radius:4px;transition:background 160ms}.hour-column.selected .hour-track,.hour-column:hover .hour-track{background:var(--surface-hover)}.event-bar{display:flex;flex-direction:column;width:min(15px,70%);border-radius:3px 3px 0 0;overflow:hidden;transition:height 350ms var(--ease)}.normal-part{background:var(--chart-capacity);min-height:0}.warning-part{background:var(--chart-warn);min-height:0}.hour-column.selected .normal-part{background:var(--chart-usage)}.warning-indicator{position:absolute;width:4px;height:4px;background:var(--chart-warn);border-radius:50%}.hour-label{font-size:10px;line-height:22px;font-variant-numeric:tabular-nums}.hour-column.selected .hour-label{color:var(--text-1);font-weight:600}
.event-readout{display:flex;align-items:center;justify-content:space-between;gap:10px;background:var(--surface-subtle);border:1px solid var(--border);padding:9px 11px;border-radius:7px;margin-top:13px;font-size:11px;color:var(--text-2);font-variant-numeric:tabular-nums}.event-readout>span:last-child{display:flex;align-items:center;gap:6px}.event-readout b{font-weight:600;color:var(--text-1);margin-right:6px}.muted{color:var(--text-3);margin-left:4px}.event-help{display:flex;justify-content:space-between;gap:8px;margin:9px 0 0;font-size:10px;color:var(--text-3)}.event-empty{padding:25px 0;text-align:center;color:var(--text-2);font-size:12px}
@media(max-width:700px){.event-chart{padding:18px 16px 13px}.event-stats{gap:22px}.event-total{padding-right:20px}.interval{display:none}.hour-label.minor{visibility:hidden}.event-help span{display:none}.event-readout{flex-wrap:wrap}}
@media(prefers-reduced-motion:reduce){.event-bar,.hour-track{transition:none}}
</style>
