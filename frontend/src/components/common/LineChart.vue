<script setup lang="ts">
import { computed, ref, useId, onMounted, onUnmounted, watch } from 'vue'
import { chartDomain, cleanPoints, nearestPoint } from '../../utils/chartData'
import { fmtDateTime } from '../../utils/format'
export interface ChartSeries { name: string; label: string; points: [number, number][]; color: string; dashed?: boolean; area?: boolean }
const props = withDefaults(defineProps<{
  series: ChartSeries[]; format: (v: number) => string; markers?: {ts: number; label: string}[]; height?: number; label?: string; axisUnit?: number
}>(), {height: 170, label: '资源历史趋势', axisUnit: 1})
const root = ref<HTMLElement>(), width = ref(460), cursor = ref<number | null>(null)
const gradientId = useId(), hintId = useId()
let observer: ResizeObserver | undefined
const pad = {l: 52, r: 12, t: 20, b: 28}
const plotW = computed(() => Math.max(1, width.value - pad.l - pad.r)), plotH = computed(() => props.height - pad.t - pad.b)
const data = computed(() => props.series.map(s => ({...s, points: cleanPoints(s.points)})))
const domain = computed(() => chartDomain(data.value, props.axisUnit))
const x = (t: number) => pad.l + (t - domain.value!.t0) / (domain.value!.t1 - domain.value!.t0) * plotW.value
const y = (v: number) => pad.t + plotH.value * (1 - v / domain.value!.max)
const paths = computed(() => data.value.map(s => {
 if (!domain.value || !s.points.length) return {line: '', area: ''}
 const line = s.points.map(([t,v], i) => `${i ? 'L' : 'M'}${x(t).toFixed(2)},${y(v).toFixed(2)}`).join(' ')
 return {line, area: `${line} L${x(s.points.at(-1)![0])},${y(0)} L${x(s.points[0]![0])},${y(0)} Z`}
}))
const yTicks = computed(() => {
 if (!domain.value) return []
 const {max, step} = domain.value
 return Array.from({length: Math.round(max / step) + 1}, (_, i) => ({value: i * step, y: y(i * step)}))
})
const timeText = (time: number) => {
 const date = new Date(time * 1000)
 return domain.value && domain.value.t1 - domain.value.t0 > 172800 ? `${date.getMonth()+1}/${date.getDate()}` : date.toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false})
}
const xTicks = computed(() => {
 if (!domain.value) return []
 const n = width.value < 370 ? 2 : 4
 return Array.from({length:n+1},(_,i) => {const t=domain.value!.t0+(domain.value!.t1-domain.value!.t0)*i/n;return{x:x(t),text:timeText(t),anchor:i===0?'start':i===n?'end':'middle'}})
})
const reference = computed(() => data.value.find(s=>s.points.length)?.points ?? [])
const hover = computed(() => {
 if (cursor.value == null || !domain.value) return null
 const point = nearestPoint(reference.value, cursor.value)
 if (!point) return null
 return {time: point[0], x:x(point[0]), rows:data.value.flatMap(s => {const p=nearestPoint(s.points,point[0]);return p?[{...s,value:p[1],time:p[0]}]:[]})}
})
const tooltipLeft = computed(() => Math.min(Math.max((hover.value?.x ?? 0) + 12, 0), Math.max(0,width.value - 188)))
const markers = computed(() => props.markers?.filter(m => domain.value && m.ts >= domain.value.t0 && m.ts <= domain.value.t1).slice(-8) ?? [])
function move(e: MouseEvent) {
 if (!domain.value) return
 const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
 const px = e.clientX - rect.left
 cursor.value = domain.value.t0 + Math.min(1,Math.max(0,(px-pad.l)/plotW.value)) * (domain.value.t1-domain.value.t0)
}
function key(e: KeyboardEvent) {
 if (e.key==='Escape') {cursor.value=null;return}
 if (!['ArrowLeft','ArrowRight','Home','End'].includes(e.key) || !reference.value.length) return
 e.preventDefault()
 const p=nearestPoint(reference.value,cursor.value ?? Infinity)
 let i=p?reference.value.indexOf(p):reference.value.length-1
 i=e.key==='Home'?0:e.key==='End'?reference.value.length-1:Math.max(0,Math.min(reference.value.length-1,i+(e.key==='ArrowLeft'?-1:1)))
 cursor.value=reference.value[i]![0]
}
watch(()=>props.series,()=>cursor.value=null)
onMounted(()=>{if(root.value){width.value=root.value.clientWidth;observer=new ResizeObserver(entries=>{width.value=entries[0]?.contentRect.width||460});observer.observe(root.value)}})
onUnmounted(()=>observer?.disconnect())
</script>

<template>
 <div ref="root" class="trend-chart" role="group" :aria-label="label" tabindex="0" :aria-describedby="hintId" @keydown="key" @blur="cursor=null" @pointerleave="cursor=null">
  <svg :viewBox="`0 0 ${width} ${height}`" :height="height" class="trend-svg" aria-hidden="true" @pointermove="move" @click="move">
   <defs><linearGradient :id="gradientId" x1="0" x2="0" y1="0" y2="1"><stop offset="0%" stop-color="var(--chart-usage)" stop-opacity=".14"/><stop offset="100%" stop-color="var(--chart-usage)" stop-opacity=".015"/></linearGradient></defs>
   <g v-for="t in yTicks" :key="t.value"><line :x1="pad.l" :x2="width-pad.r" :y1="t.y" :y2="t.y" stroke="var(--border)" :stroke-dasharray="t.value?'3 5':undefined"/><text :x="pad.l-9" :y="t.y+3" text-anchor="end" class="tick">{{ format(t.value) }}</text></g>
   <text v-for="t in xTicks" :key="t.x" :x="t.x" :y="height-7" :text-anchor="t.anchor" class="tick">{{t.text}}</text>
   <g v-for="(s,i) in data" :key="s.name">
    <path v-if="s.area" :d="paths[i]?.area" :fill="`url(#${gradientId})`"/>
    <path :d="paths[i]?.line" fill="none" :stroke="s.color" :stroke-width="s.area?1.9:1.5" :stroke-dasharray="s.dashed?'4 4':undefined" stroke-linejoin="round" stroke-linecap="round"/>
    <circle v-if="domain&&s.points.length===1" :cx="x(s.points[0]![0])" :cy="y(s.points[0]![1])" r="2.5" :fill="s.color"/>
   </g>
   <g v-for="m in markers" :key="m.ts+'-'+m.label"><title>{{fmtDateTime(new Date(m.ts*1000).toISOString())}} · {{m.label}}</title><line :x1="x(m.ts)" :x2="x(m.ts)" :y1="pad.t" :y2="height-pad.b" stroke="var(--control-hover)" stroke-dasharray="2 4"/><circle :cx="x(m.ts)" :cy="pad.t-6" r="2" fill="var(--text-3)"/></g>
   <g v-if="hover"><line :x1="hover.x" :x2="hover.x" :y1="pad.t" :y2="height-pad.b" stroke="var(--control-hover)"/><circle v-for="s in hover.rows" :key="s.name" :cx="hover.x" :cy="y(s.value)" r="3" :fill="s.color" stroke="var(--panel)" stroke-width="1.5"/></g>
  </svg>
  <div v-if="hover" class="chart-tooltip" :style="{left:tooltipLeft+'px'}"><p>{{fmtDateTime(new Date(hover.time*1000).toISOString())}}</p><div v-for="s in hover.rows" :key="s.name"><i :style="{background:s.color}"></i><span>{{s.label}}</span><b>{{format(s.value)}}</b></div></div>
  <div v-if="!domain" class="chart-empty">暂无采样数据</div>
  <span :id="hintId" class="sr-hint">使用左右方向键查看采样，Home 和 End 跳至首末点，Esc 退出。</span>
  <div class="chart-legend"><span v-for="s in data" :key="s.name"><i :class="{dashed:s.dashed}" :style="{borderColor:s.color}"></i>{{s.label}}</span><span v-if="markers.length" class="marker-note">· 竖线为平台变更</span></div>
  <span v-if="hover" class="sr-hint" aria-live="polite">{{fmtDateTime(new Date(hover.time*1000).toISOString())}}，{{hover.rows.map(s=>s.label+' '+format(s.value)).join('，')}}</span>
 </div>
</template>

<style scoped>
.trend-chart{position:relative;min-width:0;border-radius:8px;outline-offset:4px}.trend-svg{width:100%;display:block;overflow:visible}.tick{font:10px -apple-system,BlinkMacSystemFont,'Segoe UI',sans-serif;fill:var(--text-3);font-variant-numeric:tabular-nums}.chart-tooltip{position:absolute;top:12px;min-width:174px;max-width:188px;background:var(--surface-raised);backdrop-filter:blur(12px);border:1px solid var(--border);border-radius:9px;padding:11px 12px;box-shadow:var(--floating-shadow);pointer-events:none;font-size:11px;z-index:2}.chart-tooltip p{color:var(--text-2);margin:0 0 7px;font-size:10px}.chart-tooltip>div{display:flex;align-items:center;gap:7px;line-height:1.9}.chart-tooltip i{width:5px;height:5px;border-radius:50%}.chart-tooltip b{margin-left:auto;font-weight:600;font-variant-numeric:tabular-nums}.chart-empty{position:absolute;inset:0 0 24px;display:grid;place-items:center;font-size:12px;color:var(--text-2);background:var(--bg);border-radius:7px}.chart-legend{display:flex;align-items:center;justify-content:center;gap:18px;font-size:10px;color:var(--text-2);padding-top:10px;min-height:27px}.chart-legend>span{display:inline-flex;align-items:center;gap:6px}.chart-legend i{display:inline-block;width:15px;border-top:2px solid}.chart-legend i.dashed{border-top-style:dashed}.marker-note{margin-left:auto}.sr-hint{position:absolute;width:1px;height:1px;padding:0;margin:-1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap;border:0}@media(max-width:480px){.chart-legend{gap:12px}.marker-note{display:none}}
</style>
