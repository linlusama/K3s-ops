<script setup lang="ts">
import OpsSelect from '../common/OpsSelect.vue'
import OpsIcon from '../common/OpsIcon.vue'
import LogTimeRange from './LogTimeRange.vue'
import {ref,watch,nextTick,onUnmounted,computed} from 'vue'
import {podApi} from '../../api/endpoints'
import {logTimeSelection,localDateTimeInput,splitContainerLog,type LogRange} from '../../utils/logTimeRange'
import {instanceLogLocation,type InstanceLogSelection} from '../../utils/instanceLogs'
import {useRouter} from 'vue-router'
import {useAuthStore} from '../../stores/auth'
import {useScopeStore} from '../../stores/scope'
import {useLogWorkspaceFocus} from '../../composables/logWorkspace'
import {logLevel} from '../../utils/logPresentation'
import LogExportDialog from '../observability/LogExportDialog.vue'
const props=defineProps<{ns:string;pod:string;selection?:InstanceLogSelection&{environment?:string;business?:string};workspace?:boolean;allowFocus?:boolean}>()
const router=useRouter(),auth=useAuthStore(),scope=useScopeStore()
const containers=ref<string[]>([]),container=ref(''),tail=ref(500),lines=ref<string[]>([]),truncated=ref(false)
const range=ref<LogRange>('1h'),start=ref(''),end=ref(''),previous=ref(false),timestamps=ref(true),loadedSignature=ref('')
const follow=ref(false),connected=ref(false),error=ref(''),loading=ref(false),box=ref<HTMLElement|null>(null),autoScroll=ref(true)
const selectedTime=computed(()=>logTimeSelection(range.value,start.value,end.value)),signature=computed(()=>JSON.stringify([container.value,tail.value,range.value,start.value,end.value,previous.value]))
const dirty=computed(()=>!!loadedSignature.value&&loadedSignature.value!==signature.value)
const detachedHref=computed(()=>!auth.can('page.observability')||!container.value||selectedTime.value.error?undefined:router.resolve(instanceLogLocation({namespace:props.ns,pod:props.pod,container:container.value,range:range.value,start:selectedTime.value.value?.start,end:selectedTime.value.value?.end,previous:previous.value,tailLines:tail.value,environment:props.selection?.environment??scope.envId,business:props.selection?.business??scope.businessId})).href)
const wrap=ref(true),workspaceFocus=useLogWorkspaceFocus(),focused=computed(()=>!!props.allowFocus&&!!workspaceFocus?.value)
const exportOpen=ref(false)
const exportScope=computed(()=>({ns:props.ns,environment:props.selection?.environment??scope.envId,business:props.selection?.business??scope.businessId,range:'1h' as const}))
const exportTarget=computed(()=>({namespace:props.ns,pod:props.pod,container:container.value,previous:previous.value}))
function toggleFocus(){if(props.allowFocus&&workspaceFocus)workspaceFocus.value=!workspaceFocus.value}
function workspaceKey(e:KeyboardEvent){if(e.key==='Escape'&&focused.value){e.preventDefault();e.stopPropagation();toggleFocus()}}
const rendered=computed(()=>lines.value.map(line=>{const parsed=splitContainerLog(line),match=parsed.body.match(/(?:^|[\s[\]":,])(FATAL|ERROR|WARN(?:ING)?|INFO|DEBUG|TRACE)(?=[\s\]":,]|$)/i);return {...parsed,level:logLevel(match?.[1]||'')}}))
let es:EventSource|null=null,logRequest=0,targetRequest=0,disposed=false,configuringTarget=false,podAvailable=false,reconnectTimer:ReturnType<typeof setTimeout>|null=null
function stopStream(){if(reconnectTimer)clearTimeout(reconnectTimer);reconnectTimer=null;es?.close();es=null;connected.value=false}
function scrollBottom(){if(autoScroll.value)void nextTick(()=>{if(box.value)box.value.scrollTop=box.value.scrollHeight})}
function validContainer(){if(!podAvailable){error.value=error.value||'目标实例暂不可读取，请从原实例重新打开。';return false}if(!container.value||!containers.value.includes(container.value)){error.value='目标容器已不存在，请明确选择当前容器后查询。';return false}return true}
async function loadOnce(){if(!validContainer())return;if(!selectedTime.value.value){error.value=selectedTime.value.error;return};const request=++logRequest,selection={...selectedTime.value.value},sig=signature.value;loading.value=true;error.value='';lines.value=[]
 try{const d=await podApi.logs(props.ns,props.pod,{container:container.value,tailLines:tail.value,previous:previous.value,timestamps:true,...selection});if(disposed||request!==logRequest)return;lines.value=d.lines||[];truncated.value=d.truncated;loadedSignature.value=sig;scrollBottom()}
 catch(e){if(!disposed&&request===logRequest)error.value=(e as Error).message}finally{if(!disposed&&request===logRequest)loading.value=false}}
function startStream(){if(disposed||!follow.value||!selectedTime.value.value||range.value==='custom'||previous.value)return;if(!validContainer()){follow.value=false;return}const selection={...selectedTime.value.value};++logRequest;loading.value=false;truncated.value=false;stopStream();lines.value=[];error.value='';loadedSignature.value=signature.value
 const stream=new EventSource(podApi.logStreamURL(props.ns,props.pod,container.value||undefined,tail.value,selection));es=stream
 stream.addEventListener('open',()=>{if(es===stream){connected.value=true;error.value=''}})
 stream.addEventListener('log',ev=>{if(es!==stream)return;try{const d=JSON.parse((ev as MessageEvent).data) as {line:string};lines.value.push(d.line);if(lines.value.length>5000){lines.value.splice(0,lines.value.length-5000);truncated.value=true};scrollBottom()}catch{}})
 stream.addEventListener('end',()=>{if(es===stream){follow.value=false;stopStream()}})
 stream.addEventListener('error',ev=>{if(es!==stream||!follow.value||disposed)return;const data=(ev as MessageEvent).data;if(data){try{error.value=(JSON.parse(data) as {message:string}).message}catch{error.value='日志流已结束'};follow.value=false;stopStream();return};stopStream();error.value='日志流中断，3 秒后重新连接所选时间范围。';reconnectTimer=setTimeout(startStream,3000)})}
function toggleFollow(){if(range.value==='custom'||previous.value||selectedTime.value.error)return;follow.value=!follow.value;if(follow.value)startStream();else{stopStream();void loadOnce()}}
function query(){follow.value=false;stopStream();void loadOnce()}
function optionsChanged(){++logRequest;loading.value=false;stopStream();follow.value=false;if(range.value!=='custom')void loadOnce()}
watch(range,value=>{if(value==='custom'){const now=new Date();if(!start.value)start.value=localDateTimeInput(new Date(now.getTime()-3600000));if(!end.value)end.value=localDateTimeInput(now)}})
watch([range,start,end,previous],()=>{if(!configuringTarget)optionsChanged()},{flush:'post'})
watch([()=>props.ns,()=>props.pod,()=>JSON.stringify(props.selection||{})],async()=>{const ticket=++targetRequest;++logRequest;configuringTarget=true;podAvailable=false;container.value='';containers.value=[];lines.value=[];loadedSignature.value='';error.value='';stopStream();follow.value=false;loading.value=true
 const initial=props.selection;range.value=initial?.range||'1h';start.value=initial?.start?localDateTimeInput(new Date(initial.start)):'';end.value=initial?.end?localDateTimeInput(new Date(initial.end)):'';previous.value=!!initial?.previous;tail.value=initial?.tailLines||500
 await nextTick();if(disposed||ticket!==targetRequest)return
 try{const d=await podApi.detail(props.ns,props.pod);if(disposed||ticket!==targetRequest)return;containers.value=(d.pod.containers||[]).map(c=>c.name);podAvailable=true;container.value=initial?.container||containers.value[0]||'';if(!containers.value.length)throw Error('目标实例中没有可读取的容器。');if(initial?.container&&!containers.value.includes(initial.container))throw Error('目标容器 '+initial.container+' 已不存在，请明确选择当前容器后查询。')}
 catch(e){if(!disposed&&ticket===targetRequest){error.value=(e as Error).message;loading.value=false}return}
 finally{if(!disposed&&ticket===targetRequest)configuringTarget=false}
 if(!disposed&&ticket===targetRequest)void loadOnce()
},{immediate:true})
onUnmounted(()=>{disposed=true;++logRequest;++targetRequest;stopStream()})
</script>
<template>
 <div class="logviewer" :class="{'workspace-layout':workspace}" @keydown="workspaceKey">
  <section class="log-time-panel"><LogTimeRange v-model="range" v-model:start="start" v-model:end="end" :error="selectedTime.error" :compact="workspace"/><div class="time-actions"><span>{{range==='custom'?'固定起止时段 · 仅查询该区间内日志':'查询所选时段内仍被节点保留的日志'}}</span><button class="btn primary" :disabled="loading||!!selectedTime.error" @click="query"><OpsIcon :name="loading?'loader':'search'" :size="14" :class="{'is-spinning':loading}"/>{{loading?'查询中…':'查询日志'}}</button></div></section>
  <div class="toolbar"><OpsSelect v-model="container" label="日志容器" :options="containers.length?containers.map(c=>({value:c,label:c})):[{value:'',label:'默认容器'}]" @change="optionsChanged"/><OpsSelect :model-value="String(tail)" label="日志行数" :disabled="follow" :options="[100,500,2000,5000].map(n=>({value:String(n),label:'最多 '+n+' 行'}))" @update:model-value="tail=Number($event)" @change="optionsChanged"/><button class="btn" :class="{primary:follow}" :disabled="range==='custom'||previous||!!selectedTime.error" :title="range==='custom'||previous?'固定时段与上次运行日志仅支持查询':'持续跟随当前容器的新日志'" @click="toggleFollow"><OpsIcon :name="follow?'pause':'play'" :size="13"/>{{follow?(connected?'跟随中':'连接中'):'跟随日志'}}</button><label class="toggle"><input v-model="previous" type="checkbox"/>上次运行</label><label class="toggle"><input v-model="timestamps" type="checkbox"/>显示时间</label><label class="toggle"><input v-model="wrap" type="checkbox"/>自动换行</label><label class="toggle"><input v-model="autoScroll" type="checkbox"/>自动滚动</label><a v-if="detachedHref&&!allowFocus" class="btn" :href="detachedHref" target="_blank" rel="noopener noreferrer" aria-label="在新页签打开实例日志">新页签<OpsIcon name="external" :size="13"/></a><button class="btn" :disabled="!container||!!selectedTime.error" :title="container?'导出该容器的日志文件':'等待容器就绪'" @click="exportOpen=true"><OpsIcon name="download" :size="13"/>导出</button><button v-if="allowFocus" class="btn" :aria-pressed="focused" @click="toggleFocus"><OpsIcon :name="focused?'minimize':'maximize'" :size="14"/>{{focused?'退出专注':'专注模式'}}</button><span class="count">{{lines.length}} 行</span></div>
  <p v-if="dirty" class="query-notice" role="status">时间范围已修改，点击“查询日志”刷新结果。</p><p v-if="error" class="form-error" role="alert">{{error}}</p>
  <div ref="box" class="console mono" :class="{'no-wrap':!wrap}" :aria-busy="loading" aria-label="Pod 日志内容"><div v-if="loading" class="hint">正在读取所选时段…</div><div v-else-if="!lines.length" class="hint">{{error?'日志读取失败，请调整条件后重试。':'所选时间范围内没有日志，可扩大时段或选择“全部保留日志”。'}}</div><div v-for="(line,i) in rendered" :key="i" class="line" :class="[{timed:timestamps&&line.time},line.level.toLowerCase()]"><time v-if="timestamps&&line.time">{{line.time}}</time><span>{{line.body}}</span></div></div>
  <p class="retention-note"><OpsIcon name="clock" :size="12"/><span>时间按本地时区展示；日志轮转、容器重建或 Pod 删除后，较早记录可能已不存在。{{truncated?'当前结果达到行数或扫描上限，请缩短时段。':''}}</span></p>
  <LogExportDialog :open="exportOpen" :scope="exportScope" :target="exportTarget" editable :current-time="selectedTime.error?undefined:selectedTime.value" :time-error="selectedTime.error" @close="exportOpen=false"/>
 </div>
</template>
<style scoped>
.logviewer{display:flex;flex-direction:column;gap:13px;min-width:0}.log-time-panel{padding:16px;border:1px solid var(--border);border-radius:11px;background:var(--surface-subtle)}.time-actions{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:14px}.time-actions>span{font-size:10px;color:var(--text-2);line-height:1.8}.time-actions .btn{font-size:11px;min-height:33px;flex-shrink:0}.toolbar{display:flex;align-items:center;gap:9px;flex-wrap:wrap}.toolbar .btn{font-size:11px;min-height:35px}.toggle{display:inline-flex;align-items:center;gap:5px;font-size:11px;color:var(--text-2);white-space:nowrap}.count{font-size:11px;margin-left:auto;color:var(--text-2)}.console{background:#20252b;color:#e1e6ec;border:1px solid #2c343d;border-radius:11px;padding:13px 15px;height:420px;overflow:auto;font-size:11px;line-height:1.85;overscroll-behavior:contain}.line{white-space:pre-wrap;overflow-wrap:anywhere;min-width:0}.line.timed{display:grid;grid-template-columns:105px minmax(0,1fr);gap:12px}.line time{color:#9faebc;font-variant-numeric:tabular-nums;white-space:nowrap}.hint{color:#b2bcc7;padding:10px 0;line-height:1.9}.retention-note{display:flex;align-items:flex-start;gap:7px;font-size:10px;line-height:1.8;color:var(--text-2);margin:0}.retention-note .ops-icon{margin-top:3px}.form-error,.query-notice{font-size:11px;line-height:1.8;margin:0}.query-notice{color:var(--warn)}@media(max-width:650px){.log-time-panel{padding:13px}.time-actions{flex-wrap:wrap}.line.timed{grid-template-columns:95px minmax(0,1fr);gap:8px}.console{padding:11px;font-size:10px;height:400px}.toolbar{gap:10px}}
.workspace-layout{height:100%;min-height:0;flex:1;gap:10px}.workspace-layout .log-time-panel{padding:10px 12px;display:flex;align-items:flex-end;justify-content:space-between;gap:12px;flex-wrap:wrap;flex-shrink:0}.workspace-layout .time-actions{margin:0;gap:10px}.workspace-layout .time-actions>span{display:none}.workspace-layout .toolbar,.workspace-layout>.form-error,.workspace-layout>.query-notice,.workspace-layout>.retention-note{flex-shrink:0}.workspace-layout .console{flex:1;height:auto;min-height:200px;font-size:12px;border-radius:9px;background:#1c2128}.console.no-wrap .line{white-space:pre;min-width:max-content}.line.error,.line.fatal{color:#ffa0a8}.line.warn{color:#e5bd7b}.line.info{color:#e1e6ec}.workspace-layout .line.timed{grid-template-columns:120px minmax(0,1fr)}.workspace-layout .line time{font-size:10px}.workspace-layout .retention-note{font-size:9px;line-height:1.6}.workspace-layout .toolbar .btn{font-size:10px;min-height:31px;padding:5px 8px}.workspace-layout .toolbar :deep(.select-trigger){font-size:11px;min-height:32px;padding:6px 9px}@media(max-width:650px){.workspace-layout .log-time-panel{padding:10px;align-items:flex-end}.workspace-layout .log-time-panel>.log-time-range{min-width:0;flex:1}.workspace-layout .console{font-size:11px;padding:9px;min-height:200px}.workspace-layout .line.timed{grid-template-columns:103px minmax(0,1fr);gap:7px}.workspace-layout .line time{font-size:9px}.workspace-layout .toolbar{gap:8px}.workspace-layout .toggle{font-size:10px}}
</style>
