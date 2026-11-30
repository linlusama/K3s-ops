<script setup lang="ts">
import {computed,onUnmounted,ref,watch} from 'vue'
import {applicationPublishApi,type ApplicationPublishConfiguration,type ApplicationPublishPlan,type PublishSettings} from '../../api/appdeploy'
import {jobApi} from '../../api/endpoints'
import type {Job} from '../../api/types'
import type {ApplicationInstance} from '../../utils/applicationDirectory'
import {accessModes,buildTemplates,publishActions,publishSettingsDraft,normalizePublishAccess,publishSettingChanges} from '../../utils/publishSettings'
import {releaseRequestID} from '../../api/releases'
import {useAuthStore} from '../../stores/auth'
import OpsSelect from './OpsSelect.vue'
import ApplicationRuntimeFields from './ApplicationRuntimeFields.vue'
import FrontendBuildFields from './FrontendBuildFields.vue'
import {appType,templatesFor} from '../../utils/applicationBuild'
import OpsIcon from './OpsIcon.vue'
import JobProgress from './JobProgress.vue'
import StatusDot from './StatusDot.vue'
const props=defineProps<{instance:ApplicationInstance;disabled?:boolean}>(),emit=defineEmits<{updated:[];locked:[value:boolean]}>(),auth=useAuthStore()
const state=ref<ApplicationPublishConfiguration|null>(null),form=ref<PublishSettings>(),loading=ref(false),editing=ref(false),busy=ref(false),error=ref(''),reason=ref(''),confirmed=ref(false),plan=ref<ApplicationPublishPlan|null>(null),job=ref<Job|null>(null),jobId=ref('')
let generation=0,disposed=false,requestId=releaseRequestID()
const identity=computed(()=>`${props.instance.ns}/${props.instance.wl.kind}/${props.instance.wl.name}`)
const ingress=computed(()=>!!form.value&&['ingress','both'].includes(form.value.exposure))
const publishTemplates=computed(()=>templatesFor(appType(form.value||state.value?.settings||{source:'image'} as PublishSettings)).filter(t=>t.value!=='node'||!!state.value?.settings.frontend))
const dirty=computed(()=>!!form.value&&!!state.value&&JSON.stringify(form.value)!==JSON.stringify(state.value.settings))
const changes=computed(()=>plan.value?publishSettingChanges(plan.value.before,plan.value.after):[])
watch([editing,busy],()=>emit('locked',editing.value||busy.value),{immediate:true})
async function load(){const ticket=++generation,i=props.instance;loading.value=true;error.value='';try{const value=await applicationPublishApi.read(i.ns,i.wl.kind,i.wl.name);if(!disposed&&ticket===generation)state.value=value}catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}finally{if(!disposed&&ticket===generation)loading.value=false}}
watch(identity,()=>{++generation;state.value=null;form.value=undefined;editing.value=false;plan.value=null;job.value=null;jobId.value='';void load()},{immediate:true})
function edit(){if(!state.value?.editable||busy.value)return;form.value=publishSettingsDraft(state.value.settings);reason.value='';error.value='';plan.value=null;job.value=null;jobId.value='';editing.value=true}
watch([()=>JSON.stringify(form.value),reason],()=>{plan.value=null;confirmed.value=false;requestId=releaseRequestID()},{flush:'sync'})
watch(()=>form.value?.exposure,value=>{if(!form.value)return;if(value!=='internal')form.value.service=true;if(!['ingress','both'].includes(value||'')){form.value.ingressHost='';form.value.ingressPath='';form.value.ingressClass='';form.value.tlsSecret=''}else if(!form.value.ingressClass)form.value.ingressClass=state.value?.ingressClasses[0]||''})
async function preview(){const i=props.instance,ticket=generation;if(!form.value||busy.value)return;const signature=JSON.stringify([form.value,reason.value]);busy.value=true;error.value='';try{const value=await applicationPublishApi.plan(i.ns,i.wl.kind,i.wl.name,normalizePublishAccess(form.value),reason.value);if(!disposed&&ticket===generation&&signature===JSON.stringify([form.value,reason.value]))plan.value=value}catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}finally{if(!disposed&&ticket===generation)busy.value=false}}
async function readJob(){if(!jobId.value)return;const id=jobId.value,ticket=generation;try{const result=await jobApi.detail(id);if(!disposed&&ticket===generation&&id===jobId.value)job.value=result}catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}}
async function submit(){const i=props.instance,ticket=generation;if(!form.value||!plan.value||!confirmed.value||busy.value)return;busy.value=true;error.value='';try{const result=await applicationPublishApi.submit(i.ns,i.wl.kind,i.wl.name,normalizePublishAccess(form.value),reason.value,plan.value.fingerprint,requestId);if(disposed||ticket!==generation)return;jobId.value=result.jobId;await readJob();editing.value=false;plan.value=null;await load();emit('updated')}catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}finally{if(!disposed)busy.value=false}}
onUnmounted(()=>{disposed=true;++generation;emit('locked',false)})
</script>
<template>
 <section class="publish-configuration" aria-label="应用发布配置">
  <header><div><h3>发布配置</h3><p>构建、运行参数和访问方式，统一保存在当前流水线。</p></div><button v-if="state?.editable&&!editing" class="btn" :disabled="disabled||busy" @click="edit"><OpsIcon name="edit" :size="15"/>编辑发布配置</button></header>
  <p v-if="loading" class="note">正在读取发布配置…</p>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!state" class="btn" @click="load">重新加载</button></div>
  <template v-if="state&&!loading">
   <template v-if="!editing">
    <p v-if="state.runtimePending" class="saved-runtime-note"><OpsIcon name="clock" :size="14"/>发布参数与当前运行实例存在差异，重新发布应用后生效。</p>
    <dl v-if="state.settings.source" class="settings-summary"><div><dt>应用类型</dt><dd>{{appType(state.settings)==='frontend'?'前端应用':'后端服务'}}</dd></div><template v-if="state.settings.frontend&&state.settings.buildTemplate==='node'"><div><dt>Node / 包管理器</dt><dd>Node {{state.settings.frontend.nodeVersion}} · {{state.settings.frontend.packageManager}}</dd></div><div><dt>构建命令</dt><dd class="mono">{{state.settings.frontend.buildCommand}}</dd></div><div><dt>静态产物目录</dt><dd class="mono">{{state.settings.frontend.outputDir}}</dd></div></template><div><dt>构建方式</dt><dd>{{state.settings.source==='git'?buildTemplates.find(v=>v.value===state!.settings.buildTemplate)?.label:'使用已有镜像'}}</dd></div><div><dt>默认作业方式</dt><dd>{{publishActions.find(v=>v.value===state!.settings.action)?.label||'—'}}</dd></div><div><dt>访问方式</dt><dd>{{state.settings.service?accessModes.find(v=>v.value===state!.settings.exposure)?.label:'不创建 Service'}}</dd></div><div v-if="state.settings.source==='git'"><dt>代码分支</dt><dd class="mono">{{state.settings.gitBranch}}</dd></div><template v-if="state.settings.runtime"><div><dt>发布副本 / 端口</dt><dd>{{state.settings.runtime.replicas}} 个 · {{state.settings.runtime.port||'无监听端口'}}</dd></div><div><dt>自定义环境变量</dt><dd>{{state.settings.runtime.env.length}} 项</dd></div></template></dl>
    <p v-if="!state.editable" class="note">{{state.reason}}</p>
   </template>
   <template v-else-if="form">
    <fieldset :disabled="busy">
     <h4>源码与构建</h4>
     <div v-if="form.source==='git'" class="form-grid">
      <label class="full">Git 仓库地址<input v-model.trim="form.gitUrl" class="field mono" aria-label="发布配置 Git 仓库地址" autocomplete="off"></label>
      <label>代码分支<input v-model.trim="form.gitBranch" class="field mono" aria-label="发布配置代码分支"></label>
      <div class="control"><span>构建方式</span><OpsSelect v-model="form.buildTemplate" :options="publishTemplates" label="发布配置构建方式"/></div>
      <label>构建目录<input v-model.trim="form.buildContext" class="field mono" placeholder="." aria-label="发布配置构建目录"><small>相对于仓库根目录。</small></label>
      <label v-if="form.buildTemplate==='dockerfile'">Dockerfile 路径<input v-model.trim="form.dockerfile" class="field mono" aria-label="发布配置 Dockerfile 路径"><small>没有 Dockerfile 的 Java 服务请选择 Maven 模板。</small></label>
      <label v-else-if="form.buildTemplate.startsWith('maven')">Jar 产物路径<input v-model.trim="form.artifactPath" class="field mono" placeholder="例如 service/target/*.jar" aria-label="发布配置 Jar 产物路径"><small>留空时自动查找唯一可执行 Jar，多模块项目建议指定。</small></label>
     </div>
     <p v-else class="note">此应用使用已有镜像，可修改默认镜像并重新发布。</p>
     <FrontendBuildFields v-if="form.buildTemplate==='node'&&form.frontend" v-model="form.frontend"/>
     <h4>默认作业方式</h4>
     <OpsSelect v-model="form.action" :options="form.source==='git'?publishActions:publishActions.filter(v=>v.value==='DEPLOY_EXISTING_IMAGE')" label="发布配置默认作业方式"/>
     <p class="note">每次发起发布时仍可单独调整；此处保存默认选项。</p>
     <label v-if="form.action==='DEPLOY_EXISTING_IMAGE'||form.source==='image'" class="standalone">默认镜像<input v-model.trim="form.image" class="field mono" aria-label="发布配置默认镜像" placeholder="当前应用仓库:版本 或 仓库@sha256:摘要"><small>必须属于当前业务应用的镜像仓库。</small></label>
     <ApplicationRuntimeFields v-if="form.runtime" v-model="form.runtime" :kind="state.kind" :runtime-exists="state.runtimeExists" :storage-classes="state.storageClasses||[]" :env-values-readable="state.envValuesReadable!==false" :disabled="busy"/>
     <h4>访问方式</h4>
     <div class="access-options"><button v-for="option in accessModes" :key="option.value" :aria-label="'发布配置访问方式：'+option.label" :aria-pressed="form.exposure===option.value" :disabled="busy||(['ingress','both'].includes(option.value)&&!state.ingressClasses.length)" @click="form.exposure=option.value as PublishSettings['exposure']"><OpsIcon :name="['ingress','both'].includes(option.value)?'globe':option.value==='nodeport'?'network':'layers'" :size="18"/><span>{{option.label}}</span><OpsIcon v-if="form.exposure===option.value" name="check" :size="14"/></button></div>
     <label class="service-toggle"><input v-model="form.service" type="checkbox" :disabled="busy||state.kind==='statefulset'||form.exposure!=='internal'" aria-label="发布配置创建 Service">创建 Service<small>多个 Pod 共用一个稳定入口。</small></label>
     <div v-if="ingress" class="form-grid ingress-fields"><label>访问域名<input v-model.trim="form.ingressHost" class="field mono" :placeholder="state.name+'.'+state.namespace+'.local'" aria-label="发布配置 Ingress 域名"></label><label>路径<input v-model.trim="form.ingressPath" class="field mono" placeholder="/" aria-label="发布配置 Ingress 路径"></label><div class="control"><span>入口控制器</span><OpsSelect v-model="form.ingressClass" :options="state.ingressClasses.map(v=>({value:v,label:v}))" label="发布配置入口控制器"/></div><div class="control"><span>TLS 证书</span><OpsSelect v-model="form.tlsSecret" :options="[{value:'',label:'HTTP · 暂不启用 TLS'},...state.tlsSecrets.map(v=>({value:v,label:v}))]" label="发布配置 TLS 证书"/></div><p class="note full">域名需要配置 DNS 或 hosts；路径原样转发到当前应用 Service。</p></div>
     <label class="standalone">修改说明<textarea v-model.trim="reason" class="field" rows="2" maxlength="1200" aria-label="发布配置修改说明" placeholder="说明本次调整的原因"/></label>
    </fieldset>
    <section v-if="plan" class="review" aria-label="发布配置变更预览"><h4>核对变更</h4><div class="target"><strong>{{state.namespace}} / {{state.name}}</strong><code>{{plan.job}}</code></div><dl><div v-for="change in changes" :key="change.label"><dt>{{change.label}}</dt><dd><span>{{change.before}}</span><OpsIcon name="right" :size="13"/><strong>{{change.after}}</strong></dd></div></dl><p v-for="warning in plan.warnings" :key="warning" class="note">{{warning}}</p><label class="confirm"><input v-model="confirmed" type="checkbox" :disabled="busy" aria-label="确认发布配置变更">我已核对业务、命名空间和上述变更。</label></section>
    <div class="actions"><button class="btn" :disabled="busy" @click="editing=false;error=''">取消</button><button v-if="!plan" class="btn primary" :disabled="busy||!dirty||reason.length<2" @click="preview">{{busy?'正在校验…':'核对变更'}}<OpsIcon name="right" :size="14"/></button><button v-else class="btn primary" :disabled="busy||!confirmed" @click="submit">{{busy?'正在保存…':plan.applyNetwork?'保存并同步访问资源':'保存发布配置'}}</button></div>
   </template>
  </template>
  <section v-if="jobId" class="task-result" aria-label="发布配置保存结果"><StatusDot :severity="job?.state==='succeeded'?'ok':'warning'" :label="job?.state==='succeeded'?'发布配置已保存':'请核对变更任务'"/><JobProgress v-if="job" :stages="job.stages||[]"/><p class="note">{{job?.result||'请刷新任务核对保存结果。'}}</p><button v-if="!job" class="btn" @click="readJob">刷新保存结果</button><router-link v-if="auth.can('page.operations')" class="btn" :to="{path:'/operations',query:{job:jobId}}">查看变更任务<OpsIcon name="right" :size="14"/></router-link></section>
 </section>
</template>
<style scoped>
.saved-runtime-note{display:flex;align-items:center;gap:8px;font-size:11px;line-height:1.8;color:var(--warn);padding:12px 14px;border:1px solid var(--warn-border);border-radius:9px;background:var(--warn-weak);margin:18px 0 0}

.publish-configuration{padding:4px 0 28px;margin:0 0 26px;border-bottom:1px solid var(--border)}header{display:flex;justify-content:space-between;align-items:flex-start;gap:18px}h3{font-size:16px;margin:0}header p,.note,small{font-size:12px;line-height:1.8;color:var(--text-2)}header p{margin:8px 0 0}header .btn{flex-shrink:0}h4{font-size:13px;margin:24px 0 16px}.settings-summary{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:22px;margin:23px 0 0}.settings-summary dt{color:var(--text-2);font-size:11px;margin-bottom:8px}.settings-summary dd{margin:0;font-size:13px}.form-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:20px}.full{grid-column:1/-1}label.standalone,.form-grid label,.control{display:grid;gap:9px;font-size:13px;min-width:0}.standalone{margin-top:22px}.field{width:100%;box-sizing:border-box}.form-grid small,.standalone small{font-size:11px}fieldset{border:0;margin:0;padding:0;min-width:0}.access-options{display:grid;grid-template-columns:1fr 1fr;gap:10px}.access-options button{display:flex;align-items:center;gap:10px;border:1px solid var(--control-border);border-radius:10px;padding:15px;background:var(--panel);font-size:12px;text-align:left;color:var(--text-1)}.access-options button span{flex:1}.access-options button[aria-pressed=true]{border-color:var(--primary);background:var(--bg);box-shadow:inset 0 0 0 1px var(--primary)}.service-toggle,.confirm{display:flex;align-items:center;gap:9px;font-size:12px;margin-top:17px;line-height:1.8;flex-wrap:wrap}.service-toggle small{font-size:11px}.service-toggle input,.confirm input{accent-color:var(--primary);width:16px;height:16px;flex-shrink:0}.ingress-fields{margin-top:22px}.review{margin-top:24px;border:1px solid var(--border);border-radius:12px;background:var(--bg);padding:20px}.review h4{margin:0 0 14px}.target{display:grid;gap:8px;font-size:12px;overflow-wrap:anywhere}.target code{font-size:11px;color:var(--text-2)}.review dl{margin:18px 0}.review dl>div{padding:12px 0;border-top:1px solid var(--border);display:grid;grid-template-columns:100px minmax(0,1fr);gap:12px;font-size:12px}.review dt{color:var(--text-2)}.review dd{display:flex;align-items:center;gap:9px;flex-wrap:wrap;margin:0;overflow-wrap:anywhere;min-width:0}.review dd>span{color:var(--text-2)}.review dd svg{flex-shrink:0}.actions{display:flex;justify-content:flex-end;gap:10px;margin-top:22px}.task-result{border:1px solid var(--border);border-radius:12px;padding:18px;margin-top:22px}.form-error{margin:16px 0;overflow-wrap:anywhere}@media(max-width:700px){header{flex-wrap:wrap}.form-grid{grid-template-columns:1fr}.review{padding:14px}.review dl>div{grid-template-columns:1fr;gap:7px}.access-options{grid-template-columns:1fr 1fr}.access-options button{padding:12px}.access-options button>svg:first-child{display:none}}
</style>
