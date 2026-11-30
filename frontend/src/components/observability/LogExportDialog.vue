<script setup lang="ts">
import {computed,ref,watch} from 'vue'
import {observationApi,type ObservationScope,type LogFieldFilter,type LogQueryOptions} from '../../api/observability'
import type {LogTimeSelection} from '../../utils/logTimeRange'
import OpsIcon from '../common/OpsIcon.vue'
import OpsSelect from '../common/OpsSelect.vue'
import DetailDrawer from '../common/DetailDrawer.vue'

export interface LogExportTarget{namespace:string;workload?:string;kind?:string;source?:string;pod?:string;container?:string;previous?:boolean}
const props=withDefaults(defineProps<{open:boolean;scope:ObservationScope;target:LogExportTarget|null;filters?:{keyword?:string;traceId?:string;level?:string;fields?:LogFieldFilter[]};editable?:boolean;currentTime?:LogTimeSelection|null;timeError?:string}>(),{editable:false,currentTime:null,timeError:''})
const emit=defineEmits<{close:[]}>()
const mode=ref<'current'|'day'>('day'),day=ref(''),keyword=ref(''),level=ref('')
const busy=ref(false),error=ref(''),result=ref('')
const today=computed(()=>{const d=new Date(),p=(n:number)=>String(n).padStart(2,'0');return `${d.getFullYear()}-${p(d.getMonth()+1)}-${p(d.getDate())}`})
const hasCurrent=computed(()=>!!props.currentTime&&!props.timeError)
watch(()=>props.open,open=>{
 if(!open)return
 mode.value=hasCurrent.value?'current':'day'
 if(!day.value)day.value=today.value
 keyword.value=props.filters?.keyword||''
 level.value=props.filters?.level||''
 error.value='';result.value=''
})
const exportTime=computed<LogTimeSelection|undefined>(()=>{
 if(mode.value==='current')return props.currentTime||undefined
 if(!day.value)return undefined
 const start=new Date(day.value+'T00:00:00'),end=new Date(day.value+'T23:59:59.999'),now=Date.now()
 if(Number.isNaN(start.getTime())||Number.isNaN(end.getTime()))return undefined
 if(start.getTime()>now)return undefined
 return {range:'custom',start:new Date(start.getTime()).toISOString(),end:new Date(Math.min(end.getTime(),now)).toISOString()}
})
const timeNote=computed(()=>{
 if(mode.value==='current')return hasCurrent.value?'按当前所选时段导出':props.timeError||'当前时段不可用，请选择导出日期'
 if(!day.value)return '请选择导出日期'
 const start=new Date(day.value+'T00:00:00')
 if(Number.isNaN(start.getTime()))return '日期无效'
 if(start.getTime()>Date.now())return '不能导出未来的日期'
 return '导出 '+day.value+' 00:00 至当天 23:59（未到时刻自动截到当前时间）'
})
const canExport=computed(()=>!!props.target&&!!exportTime.value&&!busy.value)
const summary=computed(()=>{
 const t=props.target
 if(!t)return []
 const rows:string[]=[t.namespace+(t.workload?` / ${t.workload}`:'')]
 rows.push(t.pod||'全部实例',t.container||'全部业务容器')
 if(t.previous)rows.push('上次容器运行')
 return rows
})
const filterSummary=computed(()=>{
 const f=props.filters,parts:string[]=[]
 const kw=props.editable?keyword.value.trim():(f?.keyword||'')
 const lv=props.editable?level.value:(f?.level||'')
 if(kw)parts.push('关键词='+kw)
 if(!props.editable&&f?.traceId)parts.push('TraceID='+f.traceId)
 if(lv)parts.push('级别='+lv)
 if(!props.editable)for(const v of f?.fields||[])parts.push(`${v.key}${v.operator==='equals'?'=':v.operator==='contains'?'包含':v.operator==='notEquals'?'≠':'存在'}${v.value}`)
 return parts.length?parts.join(' · '):'无（导出时间窗内全部日志记录）'
})
async function doExport(){
 const t=props.target,time=exportTime.value
 if(!t||!time){error.value=timeNote.value;return}
 busy.value=true;error.value='';result.value=''
 try{
  const options:LogQueryOptions={source:t.source||'',pod:t.pod||'',container:t.container||'',keyword:props.editable?keyword.value.trim():(props.filters?.keyword||''),traceId:props.editable?'':(props.filters?.traceId||''),level:props.editable?level.value:(props.filters?.level||''),fields:props.editable?[]:(props.filters?.fields||[]),previous:!!t.previous,range:time.range,start:time.start,end:time.end}
  const {blob,filename}=await observationApi.logExport(props.scope,options)
  const url=URL.createObjectURL(blob),a=document.createElement('a')
  a.href=url;a.download=filename
  document.body.appendChild(a);a.click();a.remove()
  setTimeout(()=>URL.revokeObjectURL(url),1000)
  result.value=`已导出 ${filename}（${Math.max(1,Math.round(blob.size/1024))} KB）`
 }catch(e){error.value=(e as Error).message}
 finally{busy.value=false}
}
</script>
<template>
 <DetailDrawer :open="open" title="导出日志" :subtitle="target?target.namespace+(target.workload?' · '+target.workload:'')+' · '+(target.pod||'全部实例'):''" wide @close="emit('close')">
  <div v-if="target" class="export-panel">
   <div class="export-mode" role="radiogroup" aria-label="导出时间模式">
    <label class="mode-option" :class="{disabled:!hasCurrent}"><input v-model="mode" type="radio" value="current" :disabled="!hasCurrent"/><span><b>当前所选时段</b><small>{{hasCurrent?'沿用页面上已选的时间范围':'当前时段不可用'}}</small></span></label>
    <label class="mode-option"><input v-model="mode" type="radio" value="day"/><span><b>指定某一天</b><small>导出该日 00:00 起的日志</small></span></label>
   </div>
   <div v-if="mode==='day'" class="day-row"><label>导出日期</label><input v-model="day" type="date" :max="today" aria-label="导出日期"/></div>
   <p class="time-note" :class="{error:!exportTime}" role="status">{{timeNote}}</p>
   <div v-if="editable" class="editable-filters">
    <input v-model="keyword" class="field" maxlength="256" placeholder="关键词筛选，可选（如订单号、异常信息）" aria-label="导出关键词"/>
    <OpsSelect v-model="level" label="导出级别" :options="[{value:'',label:'全部级别'},...['ERROR','WARN','INFO','DEBUG','TRACE','FATAL'].map(value=>({value,label:value}))]" class="level-select"/>
   </div>
   <dl class="export-summary">
    <div class="summary-row"><dt>导出对象</dt><dd><span v-for="item in summary" :key="item" class="chip">{{item}}</span></dd></div>
    <div class="summary-row"><dt>筛选条件</dt><dd>{{filterSummary}}</dd></div>
    <div class="summary-row"><dt>说明</dt><dd>导出节点仍保留的容器日志，单次最多 10 万行或 64 MB，达到上限会截断并在文件末尾注明；时间跨度最多 7 天。</dd></div>
   </dl>
   <div v-if="error" class="form-error" role="alert">{{error}}</div>
   <p v-if="result" class="export-result" role="status"><OpsIcon name="check" :size="13"/>{{result}}</p>
   <div class="export-actions"><button class="btn primary" :disabled="!canExport" @click="doExport"><OpsIcon :name="busy?'refresh':'download'" :size="14" :class="{'is-spinning':busy}"/>{{busy?'正在导出…':'导出日志文件'}}</button><span v-if="busy" class="busy-note">日志较多时导出需要一些时间，请勿关闭抽屉。</span></div>
  </div>
 </DetailDrawer>
</template>
<style scoped>
.export-panel{display:flex;flex-direction:column;gap:14px;max-width:640px}
.export-mode{display:grid;grid-template-columns:1fr 1fr;gap:10px}
.mode-option{display:flex;gap:9px;align-items:flex-start;border:1px solid var(--border);border-radius:10px;padding:11px 12px;cursor:pointer;background:var(--panel)}
.mode-option.disabled{opacity:.55;cursor:not-allowed}
.mode-option input{margin-top:2px}
.mode-option b{display:block;font-size:12px}
.mode-option small{display:block;font-size:10px;color:var(--text-2);margin-top:3px}
.day-row{display:flex;align-items:center;gap:10px}
.day-row label{font-size:11px;color:var(--text-2)}
.day-row input{border:1px solid var(--border);border-radius:8px;padding:7px 10px;font-size:12px;background:var(--panel);color:var(--text-1)}
.time-note{font-size:11px;color:var(--text-2);margin:0}
.time-note.error{color:var(--danger)}
.editable-filters{display:flex;gap:9px;flex-wrap:wrap;align-items:flex-end}
.editable-filters .field{flex:1;min-width:160px;border:1px solid var(--border);border-radius:8px;padding:8px 10px;font-size:12px;background:var(--panel);color:var(--text-1)}
.editable-filters .level-select{width:150px;flex-shrink:0}
.export-summary{margin:0;border:1px solid var(--border);border-radius:10px;padding:4px 14px;background:var(--panel)}
.summary-row{display:flex;gap:12px;padding:9px 0;border-bottom:1px solid var(--border);font-size:11px;line-height:1.8}
.summary-row:last-child{border-bottom:0}
.summary-row dt{flex-shrink:0;width:64px;color:var(--text-2)}
.summary-row dd{margin:0;min-width:0;overflow-wrap:anywhere}
.chip{display:inline-block;border:1px solid var(--border);border-radius:6px;padding:1px 7px;margin:0 5px 4px 0;font-size:10px;white-space:nowrap}
.form-error{font-size:11px;color:var(--danger)}
.export-result{display:flex;align-items:center;gap:6px;font-size:11px;color:var(--ok);margin:0}
.export-actions{display:flex;align-items:center;gap:12px;flex-wrap:wrap;padding-top:4px}
.busy-note{font-size:10px;color:var(--text-2)}
@media(max-width:650px){.export-mode{grid-template-columns:1fr}}
</style>
