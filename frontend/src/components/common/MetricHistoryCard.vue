<script setup lang="ts">
import { computed } from 'vue'
import LineChart, {type ChartSeries} from './LineChart.vue'
import OpsIcon from './OpsIcon.vue'
import { cleanPoints } from '../../utils/chartData'
import { fmtDateTime } from '../../utils/format'
const props=defineProps<{title:string;series:ChartSeries[];format:(v:number)=>string;compare:boolean;markers:{ts:number;label:string}[];loading?:boolean}>()
const latest=computed(()=>props.series.map(s=>cleanPoints(s.points).at(-1)))
const used=computed(()=>latest.value[0]),requested=computed(()=>latest.value[1]),capacity=computed(()=>latest.value[2])
const percent=computed(()=>used.value&&capacity.value&&capacity.value[1]>0?Math.round(used.value[1]/capacity.value[1]*1000)/10:null)
const visible=computed(()=>props.compare?props.series:props.series.slice(0,2))
</script>
<template>
 <article class="metric-card panel" :aria-label="title+'资源趋势'" :aria-busy="loading">
  <header class="metric-head"><h3><span class="metric-symbol"><OpsIcon :name="title==='CPU'?'activity':'server'" :size="16" /></span>{{title}}</h3><span v-if="percent!==null" class="utilization" :class="{high:percent>=80}">{{percent}}<small>% 已使用</small></span><span v-else class="utilization">暂无用量</span></header>
  <div class="metric-values">
   <div class="current-value"><span>实际使用</span><strong>{{used?format(used[1]):'—'}}</strong></div>
   <div><span><i class="requested-dot"></i>调度申请</span><b>{{requested?format(requested[1]):'—'}}</b></div>
   <div><span>集群容量</span><b>{{capacity?format(capacity[1]):'—'}}</b></div>
  </div>
  <LineChart :series="visible" :format="format" :axis-unit="title==='CPU'?1000:1024**3" :markers="markers" :label="title+'历史曲线'" />
  <footer><span>{{compare?'容量对比 · 从零起算':'用量趋势 · 纵轴自动缩放'}}</span><span>{{loading?'正在更新…':used?'样本 '+fmtDateTime(new Date(used[0]*1000).toISOString()):'等待采样'}}</span></footer>
 </article>
</template>
<style scoped>
.metric-card{padding:20px 21px 15px;min-width:0}.metric-head{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:20px}.metric-head h3{display:flex;align-items:center;gap:9px;font-size:14px;font-weight:600;margin:0}.metric-symbol{display:flex;align-items:center;justify-content:center;width:30px;height:30px;border:1px solid var(--border);background:var(--surface-subtle);border-radius:8px;color:var(--text-2)}.utilization{display:inline-flex;align-items:baseline;gap:3px;font-size:13px;font-weight:600;font-variant-numeric:tabular-nums;background:var(--surface-inset);border:1px solid var(--border);border-radius:20px;padding:4px 9px;color:var(--text-2)}.utilization small{font-size:10px;font-weight:400}.utilization.high{color:var(--warn);background:var(--warn-weak);border-color:var(--warn-border)}.metric-values{display:grid;grid-template-columns:1.2fr 1fr 1fr;gap:12px;align-items:end;margin-bottom:20px}.metric-values>div{min-width:0}.metric-values span{display:flex;align-items:center;gap:5px;font-size:11px;color:var(--text-2);white-space:nowrap}.metric-values strong{display:block;font-weight:550;font-size:29px;line-height:1.15;letter-spacing:-1px;margin-top:8px;font-variant-numeric:tabular-nums}.metric-values b{display:block;font-size:17px;font-weight:500;margin-top:8px;line-height:1.6;font-variant-numeric:tabular-nums;white-space:nowrap}.requested-dot{width:5px;height:5px;border-radius:50%;background:var(--chart-request)}.metric-card footer{display:flex;justify-content:space-between;gap:10px;border-top:1px solid var(--border);padding-top:11px;margin-top:15px;font-size:10px;color:var(--text-3);flex-wrap:wrap}@media(max-width:700px){.metric-card{padding:18px 16px 13px}.metric-values strong{font-size:27px}}
</style>
