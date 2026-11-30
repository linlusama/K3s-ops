<script setup lang="ts">
import SearchField from './SearchField.vue'
import { useAuthStore } from '../../stores/auth'
const auth=useAuthStore()
import {computed,ref,watch} from 'vue'
import {useRouter} from 'vue-router'
import {releaseApi,releaseRequestID,type RollbackOptions,type RollbackVersion} from '../../api/releases'
import {useReleaseStore,releaseActive,releaseLabel,releaseStages} from '../../stores/releases'
import {fmtDateTime} from '../../utils/format'
import DetailDrawer from './DetailDrawer.vue'
import ReleaseControls from './ReleaseControls.vue'
import OpsIcon from './OpsIcon.vue'
import StatusDot from './StatusDot.vue'
import JobProgress from './JobProgress.vue'
const props=defineProps<{open:boolean;job:string;app:string}>()
const emit=defineEmits<{close:[];publish:[]}>()
const router=useRouter(),store=useReleaseStore()
const data=ref<RollbackOptions|null>(null),loading=ref(false),error=ref(''),query=ref(''),advanced=ref(false),selected=ref(''),reason=ref(''),confirmed=ref(false),unverified=ref(false),review=ref(false),busy=ref(false),requestId=ref(''),submittedId=ref('')
let generation=0
const record=computed(()=>store.records.find(r=>r.id===submittedId.value))
const target=computed(()=>data.value?.versions?.find(v=>v.digest===selected.value))
const sorted=computed(()=>[...(data.value?.versions||[])].sort((a,b)=>Number(b.verified)-Number(a.verified)||(b.publishedAt||b.pushedAt).localeCompare(a.publishedAt||a.pushedAt)))
const matches=(v:RollbackVersion)=>[...v.tags,v.digest,String(v.number)].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())
const shown=computed(()=>sorted.value.filter(v=>(advanced.value||v.verified)&&matches(v)))
const limit=ref(10)
const recommended=computed(()=>sorted.value.find(v=>v.verified&&v.available&&!v.current))
function label(v:RollbackVersion){return v.tags.join(' / ')||v.digest.slice(0,23)+'…'}
function choose(v:RollbackVersion){selected.value=v.digest;confirmed.value=false;unverified.value=false;requestId.value=''}
async function load(){
 const current=++generation;loading.value=true;error.value='';data.value=null;selected.value='';review.value=false;confirmed.value=false;unverified.value=false;requestId.value=''
 try{const d=await releaseApi.options(props.job);if(current!==generation)return;data.value=d;const v=[...(d.versions||[])].filter(v=>v.verified&&v.available&&!v.current).sort((a,b)=>(b.publishedAt||'').localeCompare(a.publishedAt||''))[0];if(v)selected.value=v.digest}
 catch(e){if(current===generation)error.value=(e as Error).message}finally{if(current===generation)loading.value=false}
}
watch(()=>props.open,v=>{generation++;if(v){submittedId.value='';query.value='';advanced.value=false;reason.value='';void load()}},{immediate:true})
watch([query,advanced],()=>limit.value=10)
function check(){
 error.value=''
 if(!target.value||!target.value.available||target.value.current){error.value='请选择可用的历史版本。';return false}
 if(!reason.value.trim()){error.value='请填写回滚原因。';return false}
 if(!target.value.verified&&!unverified.value){error.value='请确认该镜像适用于当前环境。';return false}
 return true
}
function next(){if(check()){review.value=true;confirmed.value=false}}
async function submit(){
 if(busy.value||!check()||!data.value?.current)return
 if(!confirmed.value){error.value='请先确认回滚范围和目标版本。';return}
 busy.value=true
 const t=data.value.current
 if(!requestId.value)requestId.value=releaseRequestID()
 try{const r=await releaseApi.rollback({requestId:requestId.value,job:props.job,namespace:t.namespace,name:t.name,digest:selected.value,expectedUID:t.uid,expectedVersion:t.resourceVersion,reason:reason.value.trim(),unverifiedConfirmed:unverified.value});store.accept(r);submittedId.value=r.id;review.value=false;void store.poll()}
 catch(e){error.value=(e as Error).message}finally{busy.value=false}
}
</script>
<template>
 <DetailDrawer :open="open" :title="record?'回滚任务':review?'核对回滚方案':'回滚版本'" :subtitle="app+' · '+(data?.current?.namespace||'正在核对环境')" @close="!busy&&emit('close')">
  <div v-if="!record&&!review" class="segmented mode-switch" aria-label="发布方式"><button v-if="auth.can('jenkins.trigger')" @click="emit('publish')">发布新版本</button><button aria-pressed="true">回滚版本</button></div>
  <div v-if="loading" class="loading-block" aria-live="polite">正在核对当前镜像与发布历史…</div>
  <template v-else-if="record"><div class="task-state"><StatusDot :severity="record.status.phase==='success'?'ok':record.status.phase==='failure'?'danger':'warning'" :label="releaseLabel(record.status.phase,true)" /><span v-if="record.number">#{{record.number}}</span></div><p class="text-2">目标版本 {{record.targetLabel}}</p><JobProgress :stages="releaseStages(record)" /><ReleaseControls :record="record"/><p class="text-2">{{record.status.detail}}</p><p class="text-2">任务保存在服务器，关闭页面后继续执行和核对。</p></template>
  <template v-else-if="data?.supported&&data.current">
   <div class="current-version"><div><span class="eyebrow">当前运行</span><strong>{{data.current.image.split('/').at(-1)}}</strong></div><span class="namespace">{{data.current.namespace}}</span><small>{{data.current.name}} · {{data.current.container}} · {{data.current.replicas}} 个副本</small></div>
   <template v-if="review&&target">
    <div class="version-change"><OpsIcon name="arrow" :size="18" /><div><span class="eyebrow">回滚至</span><strong>{{label(target)}}</strong><code>{{target.digest}}</code></div></div>
    <dl class="key-values"><dt>影响范围</dt><dd>{{data.current.namespace}} / {{data.current.name}}<br>仅替换 {{data.current.container}} 镜像，保留 {{data.current.replicas}} 个副本</dd><dt>历史验证</dt><dd>{{target.verified?'已通过运行验证':'未验证 · 已确认环境兼容性'}}</dd><dt>回滚原因</dt><dd>{{reason}}</dd></dl>
    <div class="inline-note">本次使用已有镜像，不重新构建。Nacos、数据库和外部配置保持当前状态。</div>
    <div v-if="target.configChanged" class="inline-note warning">工作负载配置与该版本的历史记录不同，请确认旧版本仍能兼容。</div>
    <label class="check-row"><input v-model="confirmed" type="checkbox">我已核对目标版本、环境和影响范围，确认执行回滚。</label>
   </template>
   <template v-else>
    <div class="versions-heading"><h3>选择历史版本</h3><span>{{shown.length}} 个版本</span></div>
    <SearchField class="search-field" v-model="query" label="搜索回滚版本" placeholder="搜索版本、构建号或镜像摘要"/>
    <div class="versions" role="radiogroup" aria-label="回滚目标版本">
     <label v-for="v in shown.slice(0,limit)" :key="v.digest" class="version-option" :class="{selected:selected===v.digest,disabled:!v.available||v.current}">
      <input type="radio" name="rollback-version" :checked="selected===v.digest" :disabled="!v.available||v.current" @change="choose(v)">
      <div class="version-main"><div class="version-title"><strong>{{label(v)}}</strong><span v-if="v.current" class="version-badge">当前版本</span><span v-else-if="recommended?.digest===v.digest" class="version-badge good">推荐</span></div>
       <p>{{v.verified?'发布于 '+fmtDateTime(v.publishedAt||''):'入库于 '+fmtDateTime(v.pushedAt)}}<span v-if="v.number"> · #{{v.number}}</span></p>
       <span class="version-status" :class="v.verified?'good':'muted'">{{!v.available?'镜像已清理 · 不可回滚':v.verified?'已通过运行验证':'无本环境成功记录 · 未验证'}}</span>
       <details><summary>镜像详情</summary><code>{{v.digest}}</code><p v-if="v.job">{{v.job}} · #{{v.number}}</p><p v-if="v.configChanged">当前工作负载配置与历史记录不同</p></details>
      </div>
     </label>
    </div>
    <div v-if="!shown.length" class="version-empty">{{query?'没有匹配的版本':'暂无已验证的历史版本'}}<small v-if="!query">新发布经运行验证后会自动记录。旧镜像可从仓库入口查看。</small></div>
    <button v-if="shown.length>limit" class="btn more" @click="limit+=10">再显示 10 个版本</button>
    <button class="registry-toggle" :aria-expanded="advanced" @click="advanced=!advanced"><OpsIcon name="box" :size="15" />{{advanced?'收起未验证镜像':'从镜像仓库选择'}}<span>{{advanced?'只看已验证发布':'高级选择'}}</span></button>
    <div v-if="target&&!target.verified" class="compatibility"><strong>此版本尚未在当前环境验证</strong><p>前端镜像可能内含环境地址。请核对版本适用于 {{data.current.namespace}}，且与当前 Nacos、数据库及配置兼容。</p><label class="check-row"><input v-model="unverified" type="checkbox">已核对环境和配置兼容性</label></div>
    <label class="form-field reason"><span>回滚原因</span><textarea v-model="reason" rows="3" maxlength="300" class="field" placeholder="说明需要恢复的功能或本次故障现象" @input="requestId=''"/><small>随目标版本、执行人和结果保存在发布历史中。</small></label>
   </template>
  </template>
  <div v-else-if="data" class="unsupported"><OpsIcon name="alert"/><h3>暂不支持指定版本回滚</h3><p>{{data.reason}}</p><ul v-if="data.targets?.length"><li v-for="t in data.targets" :key="t.namespace+'/'+t.name">{{t.namespace}} / {{t.name}}</li></ul></div>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!busy" class="btn" @click="load">刷新版本列表</button></div>
  <template #footer><button class="btn" :disabled="busy" @click="review?(review=false):emit('close')">{{review?'修改方案':'关闭'}}</button><button v-if="record&&auth.can('page.operations')" class="btn primary" @click="emit('close');router.push('/operations')">查看变更任务</button><button v-else-if="!record" class="btn primary" :disabled="busy||loading||!data?.supported||!target||target.current||!target.available" @click="review?submit():next()">{{busy?'正在提交…':review?'确认回滚':'核对回滚方案'}}</button></template>
 </DetailDrawer>
</template>
<style scoped>
.mode-switch{margin-bottom:24px}.current-version{display:flex;flex-wrap:wrap;gap:12px;padding:18px;background:var(--bg);border:1px solid var(--border);border-radius:12px}.current-version>div{flex:1;min-width:0}.current-version strong,.version-change strong{display:block;font-size:15px;overflow-wrap:anywhere;margin-top:7px}.eyebrow,.current-version small{font-size:12px;color:var(--text-2)}.current-version small{width:100%}.namespace{font-size:12px;align-self:flex-start;border:1px solid var(--border);border-radius:6px;padding:4px 7px;background:var(--panel)}.versions-heading{display:flex;align-items:center;justify-content:space-between;margin:25px 0 14px}.versions-heading h3{font-size:14px;margin:0}.versions-heading span{font-size:12px;color:var(--text-2)}.search-field{margin-bottom:14px;width:100%}.version-option{display:flex;align-items:flex-start;gap:12px;padding:16px;border:1px solid var(--border);border-radius:10px;margin:9px 0;cursor:pointer;transition:border-color .15s,background .15s}.version-option:hover:not(.disabled){border-color:var(--text-2)}.version-option.selected{border-color:var(--text-1);box-shadow:0 0 0 1px var(--text-1);background:var(--bg)}.version-option.disabled{background:var(--bg);cursor:default}.version-option>input{margin-top:3px;accent-color:var(--text-1);width:16px;height:16px;flex-shrink:0}.version-main{min-width:0;flex:1}.version-title{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.version-title strong{font-size:13px;overflow-wrap:anywhere}.version-main p{font-size:12px;color:var(--text-2);line-height:1.6;margin:7px 0}.version-badge{font-size:11px;padding:3px 6px;border-radius:5px;background:var(--surface-hover)}.good{color:var(--ok)}.version-badge.good{background:var(--ok-weak)}.version-status{font-size:12px}.muted{color:var(--text-2)}details{margin-top:10px;font-size:12px;color:var(--text-2)}summary{cursor:pointer;width:fit-content}code{display:block;font-size:11px;overflow-wrap:anywhere;margin-top:8px;background:none;color:var(--text-2)}.version-empty{padding:28px 12px;text-align:center;color:var(--text-2);font-size:13px;line-height:1.8}.version-empty small{display:block;margin-top:5px}.registry-toggle{display:flex;align-items:center;gap:8px;width:100%;background:none;border:0;border-top:1px solid var(--border);padding:18px 0;color:var(--text-1);font-size:13px;cursor:pointer;margin-top:15px}.registry-toggle span{margin-left:auto;color:var(--text-2);font-size:12px}.reason{margin-top:22px}.compatibility{padding:15px;background:var(--warn-weak);border-radius:10px;font-size:12px;color:var(--warn);line-height:1.8}.compatibility strong{font-size:13px}.check-row{display:flex;align-items:flex-start;gap:9px;font-size:13px;line-height:1.8;margin:20px 0}.check-row input{margin-top:5px;accent-color:var(--text-1)}.version-change{display:flex;gap:14px;align-items:center;padding:24px 4px}.key-values{margin:0 0 24px}.inline-note{font-size:12px;line-height:1.8;margin:15px 0}.warning{background:var(--warn-weak);color:var(--warn)}.unsupported{text-align:center;padding:30px 0;color:var(--text-2);font-size:13px;line-height:1.8}.unsupported h3{color:var(--text-1)}.unsupported ul{padding:0;list-style:none;overflow-wrap:anywhere}.task-state{display:flex;gap:15px}.form-error{margin-top:18px}.form-error .btn{display:block;margin-top:10px}.more{width:100%}@media(prefers-reduced-motion:reduce){.version-option{transition:none}}
</style>
