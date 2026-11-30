<script setup lang="ts">
import SearchField from './SearchField.vue'
import {computed,onUnmounted,ref,watch} from 'vue'
import {workloadEnvironmentApi,type WorkloadEnvironment,type EnvironmentTarget,type EnvironmentVariable,type EnvironmentChange,type EnvironmentInput,type EnvironmentPlan,type EnvironmentChangeProgress} from '../../api/workloadEnvironment'
import {releaseRequestID} from '../../api/releases'
import {useAuthStore} from '../../stores/auth'
import OpsIcon from './OpsIcon.vue'
import OpsSelect from './OpsSelect.vue'
import JobProgress from './JobProgress.vue'
import EnvironmentVariableFields from './EnvironmentVariableFields.vue'

const props=defineProps<{target:EnvironmentTarget}>(),emit=defineEmits<{updated:[]}>(),auth=useAuthStore()
const state=ref<WorkloadEnvironment>(),loading=ref(false),busy=ref(false),stopping=ref(false),error=ref(''),query=ref(''),container=ref('')
const changes=ref<EnvironmentChange[]>([]),editor=ref<EnvironmentChange>(),existingName=ref(false),reason=ref('修改服务环境变量'),plan=ref<EnvironmentPlan>(),checkedInput=ref<EnvironmentInput>(),confirmed=ref(false),job=ref<EnvironmentChangeProgress>(),jobId=ref(''),reviewElement=ref<HTMLElement>()
let generation=0,pollVersion=0,disposed=false,timer:ReturnType<typeof setTimeout>|undefined,requestId=releaseRequestID()
const selected=computed(()=>state.value?.containers.find(c=>c.name===container.value))
const currentChanges=computed(()=>changes.value.filter(c=>c.container===container.value))
const dirty=computed(()=>changes.value.length>0)
const rows=computed(()=>{
 const result=(selected.value?.variables||[]).map(v=>({...v,change:currentChanges.value.find(c=>c.name===v.name)}))
 for(const change of currentChanges.value)if(!result.some(v=>v.name===change.name))result.push({name:change.name,source:'value',inherited:false,masked:false,change})
 const needle=query.value.trim().toLowerCase()
 return result.filter(v=>editor.value?.name===v.name||!needle||[v.name,v.masked?'':v.value,v.resource,v.key].join(' ').toLowerCase().includes(needle)).sort((a,b)=>a.name.localeCompare(b.name))
})
const terminal=computed(()=>!!job.value&&['succeeded','failed_preflight','failed_execute','failed_verify','partial','cancelled'].includes(job.value.state))
const identity=computed(()=>`${props.target.namespace}/${props.target.kind}/${props.target.name}`)
function invalidate(){plan.value=undefined;checkedInput.value=undefined;confirmed.value=false;requestId=releaseRequestID()}
async function load(){
 const ticket=generation;loading.value=true;error.value=''
 try{
  const result=await workloadEnvironmentApi.read(props.target)
  if(!disposed&&ticket===generation){
   state.value=result;if(!result.containers.some(c=>c.name===container.value))container.value=result.containers[0]?.name||''
   if(result.activeChange&&result.activeChange.id!==jobId.value){
    clearTimeout(timer);++pollVersion;jobId.value=result.activeChange.id;job.value=result.activeChange;busy.value=true;void poll()
   }
  }
 }catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}
 finally{if(!disposed&&ticket===generation)loading.value=false}
}
watch(identity,()=>{++generation;++pollVersion;clearTimeout(timer);state.value=undefined;changes.value=[];editor.value=undefined;invalidate();job.value=undefined;jobId.value='';busy.value=false;stopping.value=false;query.value='';void load()},{immediate:true})
watch(reason,invalidate,{flush:'sync'})
function edit(variable?:EnvironmentVariable){
 if(!state.value?.editable||busy.value)return
 const pending=variable?currentChanges.value.find(c=>c.name===variable.name):undefined
 existingName.value=!!variable
 if(pending&&!pending.delete)editor.value={...pending}
 else if(variable){
  let source: EnvironmentChange['source'] = variable.masked ? 'sensitive' : 'value'
  if (variable.source === 'secret' || variable.source === 'configmap' && (!variable.inherited || variable.masked)) {
   source = variable.source
  }
  editor.value={container:container.value,name:variable.name,source,value:source==='value'?variable.value||'':'',resource:variable.resource||'',key:variable.key||''}
 }
 else editor.value={container:container.value,name:'',source:'value',value:'',resource:'',key:''}
}
function stage(){
 const value=editor.value;if(!value)return
 if(!/^[A-Za-z_][A-Za-z0-9_.-]*$/.test(value.name)||value.name.length>253){error.value='请输入有效的环境变量名称';return}
 if(value.source==='sensitive'&&!value.value){error.value='请输入新保密值';return}
 if(['configmap','secret'].includes(value.source||'')&&(!value.resource||!value.key)){error.value='请填写引用资源名称和键名';return}
 const change:EnvironmentChange={container:value.container,name:value.name,source:value.source}
 if(value.source==='value'||value.source==='sensitive')change.value=value.value||''
 else{change.resource=value.resource;change.key=value.key}
 changes.value=changes.value.filter(c=>c.container!==change.container||c.name!==change.name).concat(change)
 editor.value=undefined;error.value='';invalidate()
}
function remove(variable:EnvironmentVariable){changes.value=changes.value.filter(c=>c.container!==container.value||c.name!==variable.name).concat({container:container.value,name:variable.name,delete:true});invalidate()}
function undo(name:string){changes.value=changes.value.filter(c=>c.container!==container.value||c.name!==name);invalidate()}
function discard(){changes.value=[];editor.value=undefined;invalidate();void load()}
function payload(action:EnvironmentInput['action']):EnvironmentInput{return {revision:state.value!.revision,environmentRevision:state.value!.environmentRevision,action,changes:action==='restart'?[]:changes.value.map(c=>({...c})),reason:reason.value.trim()||'重启服务使环境变量生效',requestId}}
async function preview(action:EnvironmentInput['action']){if(!state.value||busy.value)return;if(editor.value){stage();if(editor.value)return}const ticket=generation,input=payload(action);busy.value=true;error.value='';try{const result=await workloadEnvironmentApi.plan(props.target,input);if(!disposed&&ticket===generation){plan.value=result;checkedInput.value=input;confirmed.value=false;setTimeout(()=>reviewElement.value?.scrollIntoView({behavior:'smooth',block:'nearest'}),0)}}catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}finally{if(!disposed&&ticket===generation)busy.value=false}}
async function poll(){
 const id=jobId.value,ticket=generation,version=pollVersion;if(!id)return
 try{
  const result=await workloadEnvironmentApi.progress(props.target,id);if(disposed||ticket!==generation||id!==jobId.value||version!==pollVersion)return
  job.value=result
  if(terminal.value){busy.value=false;if(result.configurationApplied||result.state==='succeeded')changes.value=[];invalidate();await load();emit('updated')}
  else timer=setTimeout(()=>void poll(),3000)
 }catch(e){if(!disposed&&ticket===generation&&version===pollVersion){error.value=(e as Error).message;timer=setTimeout(()=>void poll(),5000)}}
}
async function stopWaiting(){
 if(!job.value?.canStopWaiting||!jobId.value||stopping.value)return
 const ticket=generation,id=jobId.value;stopping.value=true;error.value='';clearTimeout(timer);++pollVersion
 try{
  const result=await workloadEnvironmentApi.stopWaiting(props.target,id)
  if(disposed||ticket!==generation||id!==jobId.value)return
  job.value=result;busy.value=false;changes.value=[];editor.value=undefined;invalidate();await load();emit('updated')
 }catch(e){if(!disposed&&ticket===generation){error.value=(e as Error).message;void poll()}}
 finally{if(!disposed&&ticket===generation)stopping.value=false}
}
async function submit(){
 if(!plan.value||!checkedInput.value||!confirmed.value||busy.value)return
 const ticket=generation;busy.value=true;error.value=''
 try{const result=await workloadEnvironmentApi.submit(props.target,{...checkedInput.value,fingerprint:plan.value.fingerprint});if(disposed||ticket!==generation)return;++pollVersion;jobId.value=result.jobId;plan.value=undefined;checkedInput.value=undefined;editor.value=undefined;await poll()}
 catch(e){if(!disposed&&ticket===generation){busy.value=false;error.value=(e as Error).message}}
}
function sourceLabel(v:EnvironmentVariable){return v.source==='value'?'服务直接配置':v.source==='configmap'?`ConfigMap · ${v.resource} / ${v.key}`:v.source==='secret'?`Secret · ${v.resource} / ${v.key}`:v.source==='field'?`运行时字段 · ${v.key}`:'运行时字段'}
function variableLabel(v:EnvironmentVariable){
 if(v.persisted)return '本应用独立值'
 if(v.generated)return '平台默认 · 可覆盖'
 return v.inherited?'共享来源 · 可覆盖':'服务配置'
}
function display(v:EnvironmentVariable){return v.masked?'••••••':v.value??(v.source==='field'?v.key||'—':'—')}
function pendingValue(c:EnvironmentChange){return c.delete?'删除服务覆盖项':c.source==='sensitive'?'••••••':c.source==='secret'?`Secret · ${c.resource} / ${c.key}`:c.source==='configmap'?`ConfigMap · ${c.resource} / ${c.key}`:c.value||'（空值）'}
onUnmounted(()=>{disposed=true;++generation;++pollVersion;clearTimeout(timer)})
</script>

<template>
 <section class="environment-panel" aria-label="服务环境变量">
  <header class="section-heading"><div><h3>环境变量</h3><p>在变量所在行直接编辑；仅影响当前名称空间的此应用。</p></div><button class="btn" :disabled="loading||busy||dirty||!!editor" @click="load"><OpsIcon name="refresh" :size="14"/>刷新</button></header>
  <p v-if="loading&&!state" class="note">正在读取当前服务配置…</p>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!busy&&!editor" class="btn" @click="load">{{dirty?'重新加载并保留变更':'重新读取'}}</button></div>
  <template v-if="state">
   <div class="target-summary"><strong>{{state.namespace}} / {{state.name}}</strong><span>{{state.replicas}} 个副本</span><small>按应用独立保存{{state.overrideCount?' · '+state.overrideCount+' 项已保存覆盖':''}}</small></div>
   <p v-if="!state.editable" class="note">{{state.reason}}</p>
   <section v-if="jobId" class="environment-result" aria-label="环境变量变更结果"><h4>{{job?.state==='succeeded'?'变量已保存，新实例已就绪':job?.state==='cancelled'?'已停止等待，可以继续修改':job?.configurationApplied?terminal?'变量已保存，实例尚未就绪':'变量已保存，等待新实例就绪':terminal?'保存未完成，请核对任务':'正在保存环境变量'}}</h4><JobProgress v-if="job" :stages="job.stages||[]"/><p class="note">{{job?.result||'任务已提交，正在读取执行状态…'}}</p><template v-if="job?.canStopWaiting"><p class="note">配置已保存。若新实例无法启动，可停止等待，再把变量改回；停止等待会保留当前配置和 Pod。</p><button class="btn" :disabled="stopping" @click="stopWaiting">{{stopping?'正在停止等待…':'停止等待，继续修改'}}</button></template><router-link v-if="auth.can('page.operations')" class="btn" :to="{path:'/operations',query:{job:jobId}}">查看变更任务<OpsIcon name="right" :size="14"/></router-link></section>
   <div class="environment-tools"><OpsSelect v-if="state.containers.length>1" v-model="container" :options="state.containers.map(c=>({value:c.name,label:c.name}))" label="环境变量所属容器" :disabled="busy||!!editor"/><SearchField class="search" v-model="query" placeholder="搜索变量名、值或来源" label="搜索环境变量" :disabled="!!editor"/><button v-if="state.editable" class="btn" :disabled="busy||!!editor" @click="edit()"><OpsIcon name="plus" :size="14"/>新增变量</button></div>
   <div v-if="state.editable" class="environment-savebar"><div><strong>{{changes.length?'待保存 '+changes.length+' 项变更':editor?'正在编辑 '+editor.name:'独立环境配置'}}</strong><span>修改共享来源时保存为本应用覆盖值，共享配置与其他应用保持原值。</span></div><div class="row-actions"><button v-if="dirty&&!busy" class="btn" @click="discard">放弃变更</button><button class="btn" :disabled="busy||dirty||!!editor" @click="preview('restart')">重启服务</button><button class="btn primary" :disabled="busy||(!dirty&&!editor)||!!plan" @click="preview('save-restart')">保存并生效</button></div></div>
   <details v-if="state.editable" class="reason-details"><summary>操作说明</summary><input v-model="reason" class="field" maxlength="1200" :disabled="busy" aria-label="环境变量操作说明"></details>
    <section v-if="plan" ref="reviewElement" class="environment-review" aria-label="环境变量变更核对"><h4>{{plan.action==='restart'?'核对重启服务':'核对环境变量变更'}}</h4><strong>{{plan.namespace}} / {{plan.name}}</strong><dl><div v-for="v in plan.differences" :key="v.container+v.name"><dt>{{v.container}} / {{v.name}}</dt><dd><pre>{{v.before||'（空值）'}}</pre><OpsIcon name="right" :size="14"/><pre>{{v.after||'（空值）'}}</pre></dd></div></dl><p v-if="!plan.differences.length" class="note">按当前环境变量重建服务 Pod。</p><p v-for="warning in plan.warnings" :key="warning" class="note">{{warning}}</p><label class="confirmation"><input v-model="confirmed" type="checkbox" :disabled="busy" aria-label="确认环境变量变更及重启">已核对服务和变更，确认重启 Pod。</label><div class="actions"><button class="btn" :disabled="busy" @click="plan=undefined">返回修改</button><button class="btn primary" :disabled="busy||!confirmed" @click="submit">{{busy?'正在提交…':plan.action==='restart'?'确认重启服务':'确认保存并生效'}}</button></div></section>
   <section v-if="editor&&!existingName" class="variable-editor new-variable" aria-label="新增环境变量"><h4>新增变量 · {{container}}</h4><EnvironmentVariableFields v-model="editor" :disabled="busy"/><div class="actions"><button class="btn" :disabled="busy" @click="editor=undefined">取消</button><button class="btn" :disabled="busy" @click="stage">暂存，继续编辑</button><button class="btn primary" :disabled="busy" @click="preview('save-restart')">保存并生效</button></div></section>
   <p class="source-note">普通值可直接修改，保密值不回显。保存会滚动更新当前应用的 Pod；可在上方查看写入和就绪状态。</p>
   <div class="environment-table"><table class="data"><thead><tr><th>变量名</th><th>值与来源</th><th class="actions-column">操作</th></tr></thead><tbody>
    <tr v-for="row in rows" :key="row.name"
     :class="{'has-change':row.change,'is-editing':existingName&&editor?.name===row.name&&editor?.container===container}">
     <td>
      <code>{{row.name}}</code>
      <span class="variable-tag">{{variableLabel(row)}}</span>
     </td>
     <td>
      <template v-if="existingName&&editor?.name===row.name&&editor?.container===container">
       <EnvironmentVariableFields v-model="editor" existing :disabled="busy"/>
       <p class="inline-hint">仅保存到 {{state.namespace}} / {{state.name}} / {{container}}</p>
       <div class="inline-editor-actions">
        <button class="btn" :disabled="busy" @click="editor=undefined">取消</button>
        <button class="btn" :disabled="busy" @click="stage">暂存，继续编辑</button>
        <button class="btn primary" :disabled="busy" @click="preview('save-restart')">保存并生效</button>
       </div>
      </template>
      <template v-else>
       <pre>{{display(row)}}</pre><small>{{sourceLabel(row)}}</small>
       <div v-if="row.change" class="pending-value">
        <span>待{{row.change.delete?'删除':'保存'}}</span><code>{{pendingValue(row.change)}}</code>
       </div>
      </template>
     </td>
     <td>
      <div v-if="state.editable" class="row-actions">
       <button v-if="!(existingName&&editor?.name===row.name)" class="btn" :disabled="busy||!!editor"
        :aria-label="'编辑变量 '+row.name" @click="edit(row)">编辑</button>
       <button v-if="row.change" class="btn" :disabled="busy||!!editor" @click="undo(row.name)">撤销</button>
       <button v-else-if="!row.inherited&&!row.generated" class="btn" :disabled="busy||!!editor"
        :aria-label="'删除变量 '+row.name" @click="remove(row)">删除</button>
      </div>
     </td>
    </tr>
    <tr v-if="!rows.length"><td colspan="3" class="empty">{{query?'没有匹配的变量':'当前容器没有配置环境变量'}}</td></tr>
   </tbody></table></div>
   <p v-for="warning in state.warnings" :key="warning" class="note">{{warning}}</p>
  </template>
 </section>
</template>
<style scoped>
.environment-savebar{display:flex;justify-content:space-between;align-items:center;gap:15px;border:1px solid var(--border);border-radius:10px;padding:13px 15px;background:var(--bg);margin:12px 0}.environment-savebar strong{display:block;font-size:12px}.environment-savebar span{display:block;font-size:11px;color:var(--text-2);margin-top:5px}.environment-savebar>.row-actions{flex-wrap:wrap;flex-shrink:0}.environment-panel .environment-review,.environment-panel .environment-result{margin:0 0 18px}.environment-panel .new-variable{margin:14px 0}.is-editing{background:var(--bg)}.is-editing td:nth-child(2){min-width:300px}.inline-editor-actions{display:flex;justify-content:flex-end;flex-wrap:wrap;gap:8px;margin-top:12px}.inline-editor-actions .btn{font-size:11px}.inline-hint{font-size:11px;color:var(--text-2);margin:8px 0}.reason-details{font-size:12px;color:var(--text-2);margin:12px 0}.reason-details summary{cursor:pointer}.reason-details input{margin-top:8px;max-width:600px}@media(max-width:700px){.environment-savebar{align-items:flex-start;flex-direction:column}.environment-savebar>.row-actions{width:100%;justify-content:flex-end}.environment-tools{flex-wrap:wrap}}

.environment-panel{padding:6px 0 20px}.section-heading,.environment-tools,.target-summary,.row-actions,.actions{display:flex;align-items:center;gap:12px}.section-heading{justify-content:space-between;margin-bottom:20px}.section-heading h3{margin:0 0 6px}.section-heading p,.source-note,.target-summary small{color:var(--text-2);font-size:12px;line-height:1.8}.target-summary{padding:13px 15px;border:1px solid var(--border);border-radius:10px;background:var(--bg);flex-wrap:wrap;margin-bottom:18px}.target-summary strong{font-size:13px}.target-summary span{font-size:12px}.target-summary small{margin-left:auto}.environment-tools{margin-bottom:10px}.search{display:flex;align-items:center;gap:9px;flex:1;border:1px solid var(--border);border-radius:8px;padding:9px 12px}.search input{border:0;background:transparent;outline:0;color:var(--text-1);width:100%;font-size:13px}.environment-table{overflow:auto;border:1px solid var(--border);border-radius:10px}.environment-table table{margin:0}.environment-table td{vertical-align:top}.environment-table td:first-child{width:32%;max-width:280px}.environment-table code{overflow-wrap:anywhere}.environment-table td small{display:block;font-size:10px;line-height:1.7;color:var(--text-2);overflow-wrap:anywhere}.environment-table pre,.environment-review pre{font-size:12px;line-height:1.7;white-space:pre-wrap;overflow-wrap:anywhere;margin:0;font-family:var(--mono,monospace);max-height:120px;overflow:auto}.variable-tag{display:block;font-size:10px;color:var(--text-2);margin-top:5px}.actions-column{width:132px}.row-actions{gap:5px;justify-content:flex-end}.row-actions .btn{padding:5px 9px;font-size:11px}.has-change{background:var(--primary-weak)}.pending-value{display:flex;gap:8px;align-items:baseline;margin-top:8px;font-size:11px}.pending-value span{white-space:nowrap;color:var(--warn)}.pending-value code{white-space:pre-wrap}.empty{padding:25px!important;text-align:center;color:var(--text-2)}.variable-editor,.environment-review,.environment-result{border:1px solid var(--border);border-radius:10px;padding:18px;margin-top:20px}.variable-editor h4,.environment-review h4,.environment-result h4{margin:0 0 15px;font-size:14px}.variable-editor fieldset{border:0;padding:0;margin:0;display:grid;grid-template-columns:1fr 1fr;gap:15px}.variable-editor label,.variable-editor .control,.reason{display:flex;flex-direction:column;gap:7px;font-size:12px}.variable-editor .full{grid-column:1/-1}.variable-editor small{color:var(--text-2);line-height:1.8}.actions{justify-content:flex-end;margin-top:16px}.reason{margin-top:20px}.footer-actions>span{margin-right:auto;font-size:12px;color:var(--text-2)}.environment-review{background:var(--bg)}.environment-review>strong{font-size:12px}.environment-review dl>div{padding:12px 0;border-bottom:1px solid var(--border)}.environment-review dt{font-size:11px;margin-bottom:8px}.environment-review dd{display:grid;grid-template-columns:1fr 18px 1fr;gap:12px;margin:0;align-items:center}.confirmation{display:flex;align-items:center;gap:8px;font-size:12px;margin-top:18px}@media(max-width:700px){.environment-tools{flex-wrap:wrap}.target-summary small{margin-left:0}.variable-editor fieldset{grid-template-columns:1fr}.row-actions{flex-wrap:wrap}.footer-actions{flex-wrap:wrap}.footer-actions>span{width:100%}}
.section-heading>.btn{flex-shrink:0;white-space:nowrap}
@media(max-width:650px){.environment-table table,.environment-table tbody,.environment-table tr,.environment-table td{display:block;min-width:0}.environment-table thead{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}.environment-table tr{border-bottom:1px solid var(--border)}.environment-table tr:last-child{border-bottom:0}.environment-table td{border:0;white-space:normal}.environment-table td:first-child{width:auto;max-width:none;padding-bottom:8px}.environment-table .is-editing td:nth-child(2){min-width:0}.environment-table td:last-child{padding-top:0}.inline-editor-actions{justify-content:flex-start}.environment-review dd{grid-template-columns:minmax(0,1fr)}.environment-review dd>svg{transform:rotate(90deg)}}
</style>
