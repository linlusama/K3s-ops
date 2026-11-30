<script setup lang="ts">
import { computed } from 'vue'
import { businessMeta,type BusinessSummary } from '../../utils/business'
import OpsIcon from './OpsIcon.vue'
const props=withDefaults(defineProps<{modelValue:string;summaries:BusinessSummary[];expanded?:boolean;unit?:string;loading?:boolean;error?:string}>(),{unit:'个应用'})
const emit=defineEmits<{'update:modelValue':[id:string];all:[];overview:[];retry:[]}>()
const total=computed(()=>props.summaries.reduce((s,g)=>s+g.count,0))
const selected=computed(()=>props.summaries.find(g=>g.id===props.modelValue))
</script>
<template>
 <section class="business-browser" aria-label="按业务浏览">
  <div v-if="error" class="inline-note error-note" role="status">{{error}}<button class="btn" @click="emit('retry')">重新加载</button></div>
  <div class="business-browser-head">
   <template v-if="expanded"><div><h2>按业务浏览</h2><p>{{summaries.length}} 个业务分组 · {{total}} {{unit}}</p></div><button class="btn" @click="emit('all')">查看全部列表<OpsIcon name="list" :size="15" /></button></template>
   <template v-else><button class="btn" @click="emit('overview')"><OpsIcon name="grid" :size="15" />按业务分组</button><span class="business-divider"></span><span class="business-current">{{modelValue?businessMeta(modelValue).name:'全部业务'}}</span><span class="business-count">{{selected?.count??(modelValue?0:total)}} {{unit}}<template v-if="selected?.attention"> · <b>{{selected.attention}} 项需要关注</b></template></span><span class="business-context">在顶部切换环境与业务</span></template>
  </div>
  <div v-if="expanded&&loading&&!summaries.length" class="business-grid"><div v-for="i in 6" :key="i" class="business-card"><div class="skeleton"></div><div class="skeleton"></div></div></div>
  <div v-else-if="expanded" class="business-grid">
   <button v-for="g in summaries" :key="g.id" class="business-card" :aria-label="`查看 ${businessMeta(g.id).name}，${g.count} ${unit}`" @click="emit('update:modelValue',g.id)">
    <span class="business-card-top"><span class="business-code">{{businessMeta(g.id).code}}</span><OpsIcon name="arrow" :size="15" /></span>
    <strong class="business-name">{{businessMeta(g.id).name}}</strong>
    <span class="business-description">{{businessMeta(g.id).description}}</span>
    <span class="business-card-bottom"><span><b>{{g.count}}</b> {{unit}}</span><span :class="{'business-alert':g.attention}">{{g.attention?g.attention+' 项需关注':g.linked!==undefined?g.linked+' 项已关联发布':'查看列表'}}</span></span>
   </button>
   <div v-if="!summaries.length" class="business-empty">当前范围内没有{{unit.replace(/^个/,'')}}，可切换环境或命名空间查看。</div>
  </div>
 </section>
</template>
<style scoped>
.business-browser{margin:0 0 22px}.business-browser-head{display:flex;align-items:center;gap:12px;margin-bottom:16px;min-height:40px}.business-browser-head>div:first-child{flex:1}.business-browser-head h2{font-size:16px;font-weight:600;margin:0 0 4px}.business-browser-head p{font-size:12px;color:var(--text-2);margin:0}.business-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:13px}.business-card{display:flex;flex-direction:column;align-items:stretch;min-width:0;text-align:left;padding:17px 18px;border:1px solid var(--border);border-radius:12px;background:var(--panel);color:var(--text-1);transition:transform 180ms,box-shadow 180ms,border-color 180ms;cursor:pointer}.business-card:hover{transform:translateY(-2px);border-color:var(--control-hover);box-shadow:var(--card-shadow)}.business-card:focus-visible{outline:2px solid var(--primary);outline-offset:3px}.business-card-top{display:flex;align-items:center;justify-content:space-between;color:var(--text-3);margin-bottom:12px}.business-code{font-size:10px;font-weight:600;letter-spacing:1px}.business-name{font-size:15px;font-weight:600;line-height:1.5}.business-description{font-size:11px;color:var(--text-2);line-height:1.7;margin-top:5px;min-height:0}.business-card-bottom{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-top:12px;padding-top:10px;border-top:1px solid var(--border);font-size:11px;color:var(--text-2)}.business-card-bottom b{font-size:23px;letter-spacing:-.5px;font-weight:550;color:var(--text-1);margin-right:3px;font-variant-numeric:tabular-nums}.business-alert{color:var(--danger);font-weight:500}.business-current{font-size:12px;font-weight:500;color:var(--text-1)}.business-count{font-size:12px;color:var(--text-2);white-space:nowrap}.business-count b{color:var(--danger);font-weight:500}.business-context{font-size:11px;color:var(--text-2);margin-left:auto}.business-divider{height:20px;border-left:1px solid var(--border)}.business-empty{grid-column:1/-1;background:var(--panel);border:1px dashed var(--border);border-radius:12px;padding:35px;text-align:center;color:var(--text-2);font-size:13px}
@media(max-width:1250px){.business-grid{grid-template-columns:repeat(3,minmax(0,1fr))}.business-context{display:none}}@media(max-width:850px){.business-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.business-browser-head{flex-wrap:wrap}}@media(max-width:480px){.business-grid{grid-template-columns:1fr}.business-description{min-height:0}.business-card-bottom{margin-top:12px}}
@media(prefers-reduced-motion:reduce){.business-card{transition:none}.business-card:hover{transform:none}}
</style>
