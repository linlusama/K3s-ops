<script setup lang="ts">
import {computed,onMounted,reactive,ref,watch,nextTick,toRaw} from 'vue'
import {useRouter} from 'vue-router'
import {appdeployApi,defaultNacosBinding,type DeploymentSpec,type DeploymentOptions,type DeploymentPlan,type DeploymentEndpoint,type DeploymentEnv,type DeploymentEnvironmentRequirements} from '../../api/appdeploy'
import {HttpError} from '../../api/http'
import {jobApi} from '../../api/endpoints'
import type {Job} from '../../api/types'
import {useAuthStore} from '../../stores/auth'
import {usePolling} from '../../composables/usePolling'
import JobProgress from './JobProgress.vue'
import ApplicationEndpoints from './ApplicationEndpoints.vue'
import ApplicationSourceFields from './ApplicationSourceFields.vue'
import {applicationTypes,applicationTypeDraft,appType} from '../../utils/applicationBuild'
import type {ApplicationType} from '../../api/appdeploy'
import ApplicationBuildInfo from './ApplicationBuildInfo.vue'
import ApplicationNacosFields from './ApplicationNacosFields.vue'
import ApplicationNacosInfo from './ApplicationNacosInfo.vue'
import ApplicationEnvironmentFields from './ApplicationEnvironmentFields.vue'
import StatusDot from './StatusDot.vue'
import {safeWebUrl} from '../../utils/resourceEntries'
import {releaseRequestID} from '../../api/releases'
import {useLatestResult} from '../../composables/useLatestResult'
import {useScopeStore} from '../../stores/scope'
import {useBusinessStore} from '../../stores/business'
import {businessMeta} from '../../utils/business'
import {toast} from '../../utils/toast'
import {copyText} from '../../utils/clipboard'
import DetailDrawer from './DetailDrawer.vue'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
const emit=defineEmits<{close:[];created:[]}>(),router=useRouter(),scope=useScopeStore()
const auth=useAuthStore(),createdTask=ref<{jobId:string;job:string}|null>(null),task=ref<Job|null>(null),taskError=ref('')
const terminal=computed(()=>!!task.value&&['succeeded','failed_preflight','failed_execute','failed_verify','partial','cancelled'].includes(task.value.state))
const taskLabel=computed(()=>({created:'正在准备',executing:'正在生成与部署',verifying:'运行验证中',succeeded:publish.value?'应用已部署并验证':'流水线已生成',failed_execute:'执行失败',failed_verify:'运行验证未通过',partial:'需要核对',cancelled:'已中止'}[task.value?.state||'created']||'正在处理'))
async function loadTask(){if(!createdTask.value)return;try{task.value=await jobApi.detail(createdTask.value.jobId);taskError.value='';if(terminal.value)emit('created')}catch(e){taskError.value=(e as Error).message}}
usePolling(async()=>{if(createdTask.value&&!terminal.value)await loadTask()})
const options=ref<DeploymentOptions|null>(null),loading=ref(true),error=ref(''),busy=ref(false),step=ref(0),confirmed=ref(false),publish=ref(true),codeTab=ref<'manifest'|'jenkinsfile'>('manifest')
const form=reactive<DeploymentSpec>({name:'',applicationType:'backend',business:scope.businessId||'',environment:'',namespace:'',kind:'deployment',image:'',source:'git',gitUrl:'',gitBranch:'',buildTemplate:'dockerfile',buildContext:'.',dockerfile:'Dockerfile',artifactPath:'',replicas:1,port:8080,service:true,exposure:'internal',ingressHost:'',ingressPath:'',ingressClass:'',tlsSecret:'',cpuRequest:'100m',cpuLimit:'500m',memoryRequest:'128Mi',memoryLimit:'512Mi',env:[],imagePullSecret:'',storageGi:0,storageClass:'',readinessPath:'',reason:''})
const buildDrafts=new Map<ApplicationType,DeploymentSpec>()
const defaultNacosProfile = computed(() => options.value?.nacosProfiles?.find(p =>
  p.namespace === form.namespace && p.business === form.business && p.tenant === form.namespace,
))
watch(defaultNacosProfile, profile => {
  if (form.applicationType !== 'backend') return
  delete form.nacosDisabled
  form.nacos = profile ? defaultNacosBinding(profile, form.name) : undefined
})
watch(() => form.name, (name, previous) => {
  if (form.nacos?.serviceName === previous) form.nacos.serviceName = name
})
function chooseApplicationType(type:ApplicationType){
 const previous=appType(form);if(previous===type)return
 buildDrafts.set(previous,JSON.parse(JSON.stringify(form)))
 const saved=buildDrafts.get(type),next=applicationTypeDraft(form,type)
 if(saved){for(const key of ['gitUrl','gitBranch','buildTemplate','buildContext','dockerfile','artifactPath','frontend','port','readinessPath'] as const)Object.assign(next,{[key]:saved[key]})}
 if(type==='backend'){
   const profile=defaultNacosProfile.value
   if(saved?.business===form.business&&saved?.namespace===form.namespace){
     next.nacos=saved.nacos
     next.nacosDisabled=saved.nacosDisabled
   }else if(profile){
     next.nacos=defaultNacosBinding(profile,form.name)
   }
 }
 Object.assign(form,next);if(type==='frontend')delete form.nacos;else delete form.frontend
 if(type==='frontend')delete form.nacosDisabled
}
function setNacosEnabled(enabled:boolean){
 if(enabled)delete form.nacosDisabled
 else form.nacosDisabled=true
}
const wizardContent=ref<HTMLElement|null>(null)
watch(error,async message=>{if(message){await nextTick();wizardContent.value?.parentElement?.scrollTo({top:0})}})
watch([step,createdTask],async()=>{await nextTick();wizardContent.value?.parentElement?.scrollTo({top:0})})
const environmentFields = ref<InstanceType<typeof ApplicationEnvironmentFields> | null>(null)
const databaseInput = ref<HTMLInputElement | null>(null)
const environmentIssue = ref('')
const inspectionError = ref('')
const inspectionScheduled = ref(false)
const serverMissingEnvironment = ref<string[]>([])
const envScope = computed(() => JSON.stringify([form.business, form.namespace]))
const envDrafts = new Map<string, DeploymentEnv[]>()
const databaseDrafts = reactive(new Map<string, string>())
const databaseName = computed({
  get: () => databaseDrafts.get(envScope.value) ?? '',
  set: value => databaseDrafts.set(envScope.value, value),
})
const automaticRows = new WeakSet<DeploymentEnv>()
const configName = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,199}$/
const environmentDefaults = computed(() => form.applicationType === 'backend'
  ? options.value?.environmentDefaults?.[form.namespace] ?? []
  : [])
const activeEnvironmentDefaults = computed(() => environmentDefaults.value.filter(def =>
  !form.env.some(row => row.name === def.name && (row.source !== 'value' || row.value.trim())),
))

const selectedNacosConfiguration = computed(() => {
  const nacos = form.nacos
  if (form.applicationType === 'frontend' || !nacos?.config || !form.namespace || !form.business) return null
  if (!options.value?.nacosProfiles?.some(p => p.id === nacos.profile && p.namespace === form.namespace && p.business === form.business)) return null
  const configs = nacos.configs.filter(({ dataId, group }) => configName.test(dataId) && configName.test(group))
  if (!configs.length) return null
  return {
    namespace: form.namespace,
    business: form.business,
    nacos: { profile: nacos.profile, config: true, configs, fileExtension: nacos.fileExtension },
  }
})
const selection = computed(() => JSON.stringify(selectedNacosConfiguration.value))
const requirements = useLatestResult<DeploymentEnvironmentRequirements>(() => selection.value)
const inspecting = computed(() => inspectionScheduled.value || requirements.loading.value)
const detectedEnvironment = computed(() => [...new Set([
  ...(requirements.data.value?.required ?? []), ...serverMissingEnvironment.value,
])].sort())
const database = computed(() => requirements.data.value?.databasePreset)
const nameValid = computed(() => /^[A-Za-z0-9_$-]{1,64}$/.test(databaseName.value))
const jdbcURL = computed(() => nameValid.value && database.value
  ? database.value.jdbcPrefix + encodeURIComponent(databaseName.value) +
    '?useUnicode=true&characterEncoding=utf8&serverTimezone=Asia%2FShanghai&allowPublicKeyRetrieval=true'
  : '')

function databaseOverride(name: string) {
  return form.env.find(row => row.name === name && (!automaticRows.has(toRaw(row)) || row.value || row.resource || row.key))
}
const databaseRows = computed<DeploymentEnv[]>(() => {
  const profile = database.value
  const detected = detectedEnvironment.value
  if (!profile || !detected.some(name => name === 'DB_JDBC_URL' || name === 'DB_NAME')) return []
  const defaults: DeploymentEnv[] = [
    { name: 'DB_NAME', source: 'value', value: nameValid.value ? databaseName.value : '', resource: '', key: '' },
    { name: 'DB_JDBC_URL', source: 'value', value: jdbcURL.value, resource: '', key: '' },
  ]
  // A hand-entered JDBC target or host should require explicitly chosen credentials.
  if (!databaseOverride('DB_JDBC_URL') && !databaseOverride('DB_HOST') && !databaseOverride('DB_PORT')) {
    defaults.push(
      { name: 'DB_USERNAME', source: 'value', value: profile.username, resource: '', key: '' },
      { name: 'DB_PASSWORD', source: 'secret', value: '', resource: profile.passwordSecret, key: profile.passwordKey },
    )
  }
  return defaults.filter(row => detected.includes(row.name))
})
const autoDatabaseRows = computed(() => databaseRows.value.filter(row => !databaseOverride(row.name)))
const databaseNameRequired = computed(() => autoDatabaseRows.value.some(row => row.name === 'DB_JDBC_URL' || row.name === 'DB_NAME'))
const requiredEnvironment = computed(() => detectedEnvironment.value.filter(name =>
  !autoDatabaseRows.value.some(row => row.name === name) &&
  (serverMissingEnvironment.value.includes(name) || !activeEnvironmentDefaults.value.some(def => def.name === name)),
))
const submission = computed<DeploymentSpec>(() => ({
  ...form,
  env: [...form.env.filter(row => !autoDatabaseRows.value.some(defaultRow => defaultRow.name === row.name)), ...autoDatabaseRows.value],
}))
const submissionKey = computed(() => JSON.stringify(submission.value))
const preview = useLatestResult<DeploymentPlan>(() => submissionKey.value), plan = preview.data
const missingEnvironment = computed(() => requiredEnvironment.value.filter(name => {
  const row = form.env.find(item => item.name === name)
  return !row || (row.source === 'value' ? !row.value.trim() : !row.resource || !row.key)
}))

async function customizeDatabase(row: DeploymentEnv) {
  const index = form.env.findIndex(item => item.name === row.name)
  if (index < 0) form.env.push({ ...row })
  else form.env.splice(index, 1, { ...row })
  await nextTick()
  environmentFields.value?.focus(row.name)
}

function restoreDatabaseDefault(name: string) {
  const index = form.env.findIndex(row => row.name === name)
  if (index >= 0) form.env.splice(index, 1)
}
const invalidEnvironment = computed(() => {
  return environmentIssue.value ? [...new Set([...missingEnvironment.value, ...serverMissingEnvironment.value])] : []
})

async function inspectEnvironment() {
  const target = selectedNacosConfiguration.value
  if (!target) return
  inspectionScheduled.value = false
  inspectionError.value = ''
  try {
    await requirements.run(() => appdeployApi.environmentRequirements(target))
  } catch (e) {
    inspectionError.value = '未能识别 Nacos 配置的数据库变量。' + (e as Error).message
  }
}

watch(envScope, (current, previous) => {
  envDrafts.set(previous, form.env)
  form.env = envDrafts.get(current) ?? []
})
watch(selection, (_, __, onCleanup) => {
  serverMissingEnvironment.value = []
  inspectionError.value = ''
  inspectionScheduled.value = selectedNacosConfiguration.value !== null
  if (!inspectionScheduled.value) return
  const timer = setTimeout(() => void inspectEnvironment(), 400)
  onCleanup(() => clearTimeout(timer))
})
watch([requiredEnvironment, envScope], ([names]) => {
  // Allow edits made to a detected variable to survive a Data ID change.
  for (let index = form.env.length - 1; index >= 0; index--) {
    const row = form.env[index]!
    if (automaticRows.has(toRaw(row)) && !names.includes(row.name) && !row.value && !row.resource && !row.key) {
      form.env.splice(index, 1)
    }
  }
  for (const name of names) {
    if (form.env.some(row => row.name === name)) continue
    const row: DeploymentEnv = { name, source: name.endsWith('_PASSWORD') ? 'secret' : 'value', value: '', resource: '', key: '' }
    automaticRows.add(row)
    form.env.push(row)
  }
})

async function showEnvironmentIssue(names: string[], message: string) {
  step.value = 1
  error.value = ''
  confirmed.value = false
  await nextTick()
  environmentIssue.value = message
  await nextTick()
  environmentFields.value?.focus(names[0] ?? '')
}

async function handlePreviewError(e: unknown) {
  if (e instanceof HttpError && e.missingEnvironment.length) {
    serverMissingEnvironment.value = e.missingEnvironment
    await showEnvironmentIssue(e.missingEnvironment, '请补齐标记的数据库变量，并核对引用中的值已配置。')
    return
  }
  error.value = (e as Error).message
}
const environmentOptions=computed(()=>{const ids=new Set(options.value?.namespaces.map(n=>n.environment));return [...ids].map(id=>({value:id,label:options.value?.environments.find(e=>e.id===id)?.name||(id==='unassigned'?'未分配环境':id)}))})
const namespaceOptions=computed(()=>(options.value?.namespaces||[]).filter(n=>n.environment===form.environment).map(n=>({value:n.name,label:n.name,description:!n.deployable?'尚未接入 Jenkins 部署':n.frozen?'环境已冻结':'可用命名空间',disabled:n.frozen||!n.deployable})))
const businessOptions=computed(()=>(options.value?.businesses||[]).map(b=>({value:b,label:businessMeta(b).name,description:b})))
const frozen=computed(()=>options.value?.namespaces.find(n=>n.name===form.namespace)?.frozen)
const totalCPU=computed(()=>form.cpuRequest.endsWith('m')?Number.parseFloat(form.cpuRequest)*form.replicas+'m':Number.parseFloat(form.cpuRequest)*form.replicas+' 核')
const hasIngress=computed(()=>form.exposure==='ingress'||form.exposure==='both')
const external=computed(()=>form.exposure!=='internal')
const ingressHost=computed(()=>form.ingressHost||`${form.name}.${form.namespace}.local`)
const accessChoices=computed(()=>[
 {id:'internal',title:'仅集群内',desc:'Service 内部分流，不新增对外入口',icon:'layers'},
 {id:'nodeport',title:'NodePort',desc:'节点 IP + 自动分配端口，适合内网直连',icon:'network'},
 {id:'ingress',title:'Ingress',desc:'通过域名与路径访问 HTTP / HTTPS 服务',icon:'globe'},
 {id:'both',title:'Ingress + NodePort',desc:'同时提供域名入口与节点端口',icon:'globe'}].map(v=>({...v,disabled:(v.id==='ingress'||v.id==='both')&&!(options.value?.ingressClasses?.length)})))
const buildProfile=computed(()=>options.value?.buildProfiles?.find(p=>p.business===form.business&&p.namespaces.includes(form.namespace)))
watch(()=>form.source,v=>{if(v==='git'){form.image='';if(!form.imagePullSecret)form.imagePullSecret=buildProfile.value?.imagePullSecret||''}else if(form.imagePullSecret===buildProfile.value?.imagePullSecret){form.imagePullSecret=''}})
watch(buildProfile,(p,old)=>{if(form.source==='git'&&(!form.imagePullSecret||form.imagePullSecret===old?.imagePullSecret))form.imagePullSecret=p?.imagePullSecret||''})
const actualEndpoints=computed(()=>Array.isArray(task.value?.params?.accessEndpoints)?task.value!.params.accessEndpoints as DeploymentEndpoint[]:[])
watch(()=>form.exposure,()=>{if(external.value)form.service=true;if(!hasIngress.value){form.ingressHost='';form.ingressPath='';form.ingressClass='';form.tlsSecret=''}else{form.ingressClass=options.value?.ingressClasses?.find(c=>c.default)?.name||options.value?.ingressClasses?.[0]?.name||''}})
let requestId=releaseRequestID()
watch(()=>form.environment,()=>{if(!namespaceOptions.value.some(n=>n.value===form.namespace))form.namespace=namespaceOptions.value.find(n=>!n.disabled)?.value||''})
watch(()=>form.kind,v=>{if(v==='deployment'){form.storageGi=0;form.storageClass=''}else{form.service=true}})
watch(submissionKey,()=>{confirmed.value=false;environmentIssue.value='';requestId=releaseRequestID();if(step.value===2)step.value=1},{flush:'sync'})
onMounted(load)
async function load(){error.value='';loading.value=true;try{options.value=await appdeployApi.options();if(!businessOptions.value.some(b=>b.value===form.business))form.business=businessOptions.value[0]?.value||'';form.environment=scope.envId&&environmentOptions.value.some(e=>e.value===scope.envId)?scope.envId:options.value.environments.find(e=>e.kind==='business'&&environmentOptions.value.some(v=>v.value===e.id))?.id||environmentOptions.value[0]?.value||'';form.namespace=namespaceOptions.value.find(n=>!n.disabled)?.value||''}catch(e){error.value=(e as Error).message}finally{loading.value=false}}
function targetError(){if(!form.name||!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(form.name)||form.name.length>50)return '请填写有效应用名称：小写字母、数字和横线，最多 50 位';if(!form.business||!form.environment||!form.namespace)return '请选择业务、环境和命名空间';if(frozen.value)return '目标环境已冻结';return ''}
function next(){error.value=targetError();if(!error.value)step.value=1}
function returnToStep(target: number) {
  if (target >= step.value) return
  preview.invalidate()
  confirmed.value = false
  error.value = ''
  environmentIssue.value = ''
  step.value = target
}
async function review() {
  error.value = targetError()
  environmentIssue.value = ''
  if (error.value) return
  if (form.applicationType === 'backend' && defaultNacosProfile.value && !form.nacosDisabled && !form.nacos) {
    form.nacos = defaultNacosBinding(defaultNacosProfile.value, form.name)
  }
  if (form.nacos?.config && (!form.nacos.configs.length || form.nacos.configs.some(config => !config.dataId.trim()))) {
    error.value = '请填写 Nacos 配置的 Data ID。'
    return
  }
  if (databaseNameRequired.value && !nameValid.value) {
    environmentIssue.value = '请填写有效的数据库名。支持字母、数字、下划线、连字符和美元符号，最多 64 个字符。'
    await nextTick()
    databaseInput.value?.focus()
    return
  }
  if (missingEnvironment.value.length) {
    await showEnvironmentIssue(missingEnvironment.value, '请填写必填变量的值，或选择当前命名空间中的资源和键。')
    return
  }
  if (form.source === 'git' && (!form.gitUrl || !buildProfile.value)) {
    error.value = !form.gitUrl ? '请填写 Git 仓库地址' : '当前业务与命名空间未配置源码构建连接'
    return
  }
  try {
    await preview.run(() => appdeployApi.plan(JSON.parse(submissionKey.value)))
    if (plan.value) step.value = 2
  } catch (e) {
    await handlePreviewError(e)
  }
}
async function submit(){if(!plan.value?.allowed||!confirmed.value||busy.value)return;busy.value=true;error.value='';try{const result=await appdeployApi.submit(JSON.parse(submissionKey.value),plan.value.fingerprint,requestId,publish.value);createdTask.value=result;toast('部署任务已创建，正在生成 Jenkins 流水线','ok');emit('created');await Promise.allSettled([useBusinessStore().load(true),loadTask()])}catch(e){await handlePreviewError(e)}finally{busy.value=false}}
async function copyCode(){if(!plan.value)return;try{await copyText(plan.value[codeTab.value]);toast('已复制','ok')}catch{toast('请选中代码手动复制','error')}}
function download(){if(!plan.value)return;const blob=new Blob([plan.value[codeTab.value]],{type:'text/plain;charset=utf-8'}),url=URL.createObjectURL(blob),a=document.createElement('a');a.href=url;a.download=codeTab.value==='manifest'?form.name+'.yaml':'Jenkinsfile';a.click();setTimeout(()=>URL.revokeObjectURL(url),1000)}
</script>
<template>
 <DetailDrawer :open="true" title="新建应用" subtitle="配置工作负载，生成专属 Jenkins 流水线并持续跟踪发布" wide @close="!busy&&emit('close')">
  <nav v-if="!createdTask" class="wizard-steps" aria-label="应用部署步骤"><button v-for="(s,i) in ['部署目标','容器与配置','预览确认']" :key="s" :aria-current="step===i?'step':undefined" :disabled="busy||i>step" @click="returnToStep(i)"><span>{{i+1}}</span>{{s}}<OpsIcon v-if="i<step" name="check" :size="14"/></button></nav>
  <div v-if="error" class="form-error" role="alert">{{error}}<button v-if="!options" class="btn" @click="load">重新读取</button></div>
  <p v-if="loading" class="loading-state">正在读取可部署环境与授权范围…</p>
  <div v-else-if="options" ref="wizardContent" class="wizard-content">
   <template v-if="createdTask"><div class="creation-status"><span class="intro-icon"><OpsIcon :name="task?.state==='succeeded'?'check':'branch'" :size="23"/></span><h3>{{taskLabel}}</h3><p>{{form.name}} · {{form.namespace}}</p><StatusDot :severity="task?.state==='succeeded'?'ok':task?.state.startsWith('failed')?'danger':'warning'" :label="taskLabel"/></div><JobProgress v-if="task?.stages.length" :stages="task.stages"/><p class="task-message">{{task?.result||'任务已接受，正在创建专属 Jenkins 流水线。'}}</p><ApplicationBuildInfo v-if="task" :job="task"/><ApplicationNacosInfo v-if="task" :job="task"/><ApplicationEndpoints :endpoints="actualEndpoints" :ready="task?.state==='succeeded'"/><div class="target-summary"><OpsIcon name="branch" :size="17"/><code>{{createdTask.job}}</code></div><p v-if="taskError" class="form-error" role="alert">{{taskError}}<button class="btn" @click="loadTask">重新同步</button></p><a v-if="safeWebUrl(String(task?.params?.jenkinsUrl||''))" class="btn" :href="safeWebUrl(String(task?.params?.jenkinsUrl||''))" target="_blank" rel="noopener noreferrer">打开 Jenkins 任务<OpsIcon name="external" :size="15"/></a><p class="section-note">关闭窗口后任务继续执行。{{auth.can('page.operations')?'可在变更任务中持续查看进度。':'可在对应 Jenkins 任务中查看执行结果。'}}</p></template>
   <template v-else-if="step===0">
    <section class="wizard-intro"><span class="intro-icon"><OpsIcon name="box" :size="22"/></span><div><h3>把一个新应用交给平台管理</h3><p>先确定业务与部署位置。应用、配置和流水线将关联到同一业务与命名空间。</p></div></section>
    <section aria-label="应用类型"><h3 class="section-title">应用类型</h3><div class="type-options application-type-options"><button v-for="t in applicationTypes" :key="t.value" :aria-label="t.label" :aria-pressed="form.applicationType===t.value" @click="chooseApplicationType(t.value)"><OpsIcon :name="t.icon" :size="21"/><div><strong>{{t.label}}</strong><p>{{t.description}}</p></div><span class="choice-mark"><OpsIcon v-if="form.applicationType===t.value" name="check" :size="14"/></span></button></div></section>
    <div class="form-grid"><label>应用名称<span class="required">必填</span><input v-model.trim="form.name" class="field" maxlength="50" placeholder="例如 courseapp-report-api" autocomplete="off"><small>小写字母、数字或横线。此入口只创建新应用，不覆盖同名资源。</small></label><div class="control"><span>所属业务</span><OpsSelect v-model="form.business" :options="businessOptions" label="所属业务"/><small>仅列出角色已授权的业务。</small></div><div class="control"><span>目标环境</span><OpsSelect v-model="form.environment" :options="environmentOptions" label="目标环境"/></div><div class="control"><span>命名空间</span><OpsSelect v-model="form.namespace" :options="namespaceOptions" label="部署命名空间"/><small v-if="frozen" class="sev-danger">此环境已冻结，不能部署。</small></div></div>
    <h3 class="section-title">工作负载类型</h3><div class="type-options"><button v-for="t in [{id:'deployment',title:'Deployment',desc:'Web、API 与常驻服务，副本可灵活替换',icon:'layers'},{id:'statefulset',title:'StatefulSet',desc:'需要稳定实例标识或独立持久化数据的服务',icon:'database'}]" :key="t.id" :aria-label="t.title+' · '+t.desc" :aria-pressed="form.kind===t.id" @click="form.kind=t.id as DeploymentSpec['kind']"><OpsIcon :name="t.icon" :size="21"/><div><strong>{{t.title}}</strong><p>{{t.desc}}</p></div><span class="choice-mark"><OpsIcon v-if="form.kind===t.id" name="check" :size="14"/></span></button></div>
    <label class="reason-control">发布说明<textarea v-model="form.reason" class="field" rows="3" maxlength="1200" placeholder="这个新应用用于什么业务，为什么需要部署？"></textarea></label>
   </template>
   <template v-else-if="step===1">
    <div class="target-summary"><OpsIcon name="layers" :size="17"/><strong>{{form.name}}</strong><span>{{businessMeta(form.business).name}}</span><code>{{form.namespace}}</code><span>{{form.kind==='deployment'?'Deployment':'StatefulSet'}}</span></div>
    <ApplicationSourceFields :form="form" :profile="buildProfile"/>
    <ApplicationNacosFields v-if="form.applicationType!=='frontend'" v-model="form.nacos" :profiles="options.nacosProfiles||[]" :business="form.business" :namespace="form.namespace" :name="form.name" @toggle="setNacosEnabled"/>
    <p v-if="form.nacosDisabled" class="section-note">已关闭 Nacos 接入，请确认应用的配置和服务发现由项目自行管理。</p>
    <details v-if="environmentDefaults.length" class="environment-defaults">
      <summary>{{ form.namespace }} 环境默认值 · {{ activeEnvironmentDefaults.length }} 项</summary>
      <p class="section-note">已按命名空间选取中间件和 MQ。需要覆盖时，可在下方添加同名变量。</p>
      <dl>
        <div v-for="entry in environmentDefaults" :key="entry.name">
          <dt><code>{{ entry.name }}</code></dt>
          <dd v-if="!activeEnvironmentDefaults.some(item => item.name === entry.name)">由应用配置覆盖</dd>
          <dd v-else-if="entry.source === 'value'">{{ entry.value }}</dd>
          <dd v-else>{{ entry.source === 'secret' ? 'Secret 引用' : 'ConfigMap 引用' }} · {{ entry.resource }} / {{ entry.key }}</dd>
        </div>
      </dl>
    </details>
    <section v-if="databaseRows.length" class="database-config" aria-label="MySQL 数据库连接">
      <h3>MySQL 数据库连接</h3>
      <label v-if="databaseNameRequired" class="database-name">
        <span>数据库名</span>
        <input ref="databaseInput" v-model.trim="databaseName" class="field mono" placeholder="例如 sample_shop"
          maxlength="64" autocomplete="off" :aria-invalid="!!environmentIssue && !nameValid">
      </label>
      <code v-if="jdbcURL && autoDatabaseRows.some(row => row.name === 'DB_JDBC_URL')" class="database-url">{{ jdbcURL }}</code>
      <p v-if="autoDatabaseRows.some(row => row.name === 'DB_PASSWORD' || row.name === 'DB_USERNAME')" class="section-note">
        {{ form.namespace }} 的 MySQL 凭据已自动填写，密码使用 Secret 引用。
      </p>
      <details class="database-overrides">
        <summary>高级覆盖</summary>
        <div v-for="row in databaseRows" :key="row.name" class="database-override">
          <code>{{ row.name }}</code>
          <span v-if="databaseOverride(row.name)">由应用配置覆盖</span>
          <span v-else-if="row.source === 'secret'">{{ row.resource }} / {{ row.key }}</span>
          <span v-else-if="row.name === 'DB_USERNAME'">{{ row.value }}</span>
          <span v-else>由数据库名生成</span>
          <button v-if="databaseOverride(row.name)" type="button" class="btn" @click="restoreDatabaseDefault(row.name)">
            恢复自动配置
          </button>
          <button v-else type="button" class="btn" @click="customizeDatabase(row)">
            覆盖 {{ row.name }}
          </button>
        </div>
      </details>
    </section>
    <ApplicationEnvironmentFields ref="environmentFields" v-model="form.env" :namespace="form.namespace"
      :required="requiredEnvironment" :invalid="invalidEnvironment" :issue="environmentIssue"
      :checking="inspecting" :read-error="inspectionError" @retry="inspectEnvironment"/>
    <div class="form-grid"><label>副本数量<input v-model.number="form.replicas" class="field" type="number" min="1" max="20"><small>首次部署支持 1–20 个副本。</small></label><label>容器端口<input v-model.number="form.port" class="field" type="number" min="0" max="65535"><small>不监听端口的 Deployment 可填 0，并关闭 Service。</small></label></div>
    <section class="access-config"><div class="section-head"><h3>访问方式</h3><span class="section-note">{{form.replicas}} 个副本 · 共用稳定入口</span></div>
     <div class="type-options access-choices"><button v-for="t in accessChoices" :key="t.id" :disabled="t.disabled" :aria-label="'访问方式：'+t.title" :aria-pressed="form.exposure===t.id" @click="form.exposure=t.id as DeploymentSpec['exposure']"><OpsIcon :name="t.icon" :size="20"/><div><strong>{{t.title}}</strong><p>{{t.desc}}</p></div><span class="choice-mark"><OpsIcon v-if="form.exposure===t.id" name="check" :size="14"/></span></button></div>
     <p v-if="options.ingressError||!options.ingressClasses?.length" class="section-note">{{options.ingressError||'当前未检测到 Ingress 控制器，可使用 NodePort。'}}</p>
     <div class="option-row"><label><input v-model="form.service" type="checkbox" :disabled="form.kind==='statefulset'||external">创建 Service</label><span>{{form.kind==='statefulset'?(external?'保留无头 Service，并为外部访问创建独立 Service':'StatefulSet 自动创建同名无头 Service'):external?(form.exposure==='ingress'?'Ingress 通过此 Service 访问所有就绪 Pod':'统一关联所有就绪 Pod，NodePort 由集群分配'):'通过同名 Service 在集群内访问容器端口'}}</span></div>
     <div v-if="hasIngress" class="ingress-config"><div class="form-grid"><label>访问域名<span class="optional">留空自动生成</span><input v-model.trim="form.ingressHost" class="field mono" :placeholder="form.name+'.'+form.namespace+'.local'" aria-label="Ingress 域名"><small>默认 {{form.name}}.{{form.namespace}}.local，不含协议或端口。</small></label><label>访问路径<input v-model.trim="form.ingressPath" class="field mono" placeholder="/" aria-label="Ingress 路径"><small>Prefix 匹配，路径原样转发。应用需支持该路径。</small></label><div class="control"><span>Ingress 控制器</span><OpsSelect v-model="form.ingressClass" :options="(options.ingressClasses||[]).map(c=>({value:c.name,label:c.name,description:c.default?'集群默认控制器':''}))" label="Ingress 控制器"/></div><label>TLS 证书 Secret<span class="optional">选填 · 启用 HTTPS</span><input v-model.trim="form.tlsSecret" class="field mono" placeholder="同命名空间已有的 TLS Secret" aria-label="TLS 证书 Secret"><small>将校验有效期、证书私钥及域名匹配，不自动申请证书。</small></label></div><div class="dns-note"><OpsIcon name="globe" :size="17"/><p><strong>{{form.tlsSecret?'https':'http'}}://{{ingressHost}}{{form.ingressPath||'/'}}</strong><span>自动创建路由后，还需在 DNS 或 hosts 中将此域名解析到 Ingress 控制器。此处不会修改你的 DNS。</span></p></div></div>
    </section>
    <section class="wizard-section"><h3>资源与健康检查</h3><div class="form-grid resources-grid"><label>CPU 申请<input v-model.trim="form.cpuRequest" class="field mono" placeholder="100m"></label><label>CPU 上限<input v-model.trim="form.cpuLimit" class="field mono" placeholder="500m"></label><label>内存申请<input v-model.trim="form.memoryRequest" class="field mono" placeholder="128Mi"></label><label>内存上限<input v-model.trim="form.memoryLimit" class="field mono" placeholder="512Mi"></label></div><div class="form-grid secondary-fields"><label>就绪探测路径<span class="optional">选填</span><input v-model.trim="form.readinessPath" class="field mono" placeholder="例如 /health"><small>HTTP GET 探测容器端口，成功后副本才接收流量。</small></label><label>镜像拉取 Secret<span class="optional">选填</span><input v-model.trim="form.imagePullSecret" class="field mono" placeholder="例如 harbor-registry"><small>引用同命名空间已有的镜像仓库凭据。</small></label></div></section>
    <section v-if="form.kind==='statefulset'" class="wizard-section"><h3>实例持久化存储</h3><div class="form-grid"><label>每副本存储容量（Gi）<input v-model.number="form.storageGi" class="field" type="number" min="0" max="1024"><small>0 表示不创建数据卷；大于 0 时每个副本获得独立 PVC，挂载至 /data。</small></label><div class="control"><span>StorageClass</span><OpsSelect v-model="form.storageClass" :disabled="!form.storageGi" :options="options.storageClasses.map(v=>({value:v,label:v||'使用集群默认 StorageClass'}))" label="持久化存储类型"/></div></div></section>
   </template>
   <template v-else-if="plan">
    <div class="review-heading"><span class="intro-icon"><OpsIcon name="check" :size="22"/></span><div><h3>{{plan.allowed?'配置已校验，请核对部署方案':'配置需要调整'}}</h3><p>预览由服务器生成。修改任何配置后，必须重新核对。</p></div></div>
    <dl class="review-grid"><div><dt>应用 / 类型</dt><dd>{{form.name}} · {{form.applicationType==='frontend'?'前端应用':'后端服务'}} · {{form.kind==='deployment'?'Deployment':'StatefulSet'}}</dd></div><div><dt>部署目标</dt><dd>{{businessMeta(form.business).name}} · {{form.namespace}}</dd></div><div><dt>副本与资源</dt><dd>{{form.replicas}} 个副本 · 总 CPU 申请 {{totalCPU}}</dd></div><div><dt>环境变量</dt><dd>{{submission.env.length}} 项 · {{submission.env.filter(e=>e.source!=='value').length}} 项资源引用</dd></div><div class="span-2"><dt>Jenkins 流水线</dt><dd class="mono">{{plan.job}}<small v-if="plan.jenkinsView" style="display:block;margin-top:6px">环境视图 · {{plan.jenkinsView}}</small></dd></div></dl>
    <p v-if="plan.environmentDefaults?.length" class="section-note">将注入 {{ plan.environmentDefaults.length }} 项 {{ form.namespace }} 中间件与 MQ 默认值。</p>
    <ApplicationBuildInfo :spec="form" :plan="plan"/>
    <ApplicationNacosInfo :plan="plan.nacos"/>
    <ApplicationEndpoints :endpoints="plan.endpoints||[]"/>
    <p v-for="b in plan.blockers" :key="b" class="form-error">{{b}}</p><div v-if="plan.warnings.length" class="review-warnings"><OpsIcon name="alert" :size="17"/><ul><li v-for="w in plan.warnings" :key="w">{{w}}</li></ul></div>
    <div class="code-heading"><div class="segmented"><button :aria-pressed="codeTab==='manifest'" @click="codeTab='manifest'">Kubernetes YAML</button><button :aria-pressed="codeTab==='jenkinsfile'" @click="codeTab='jenkinsfile'">Jenkinsfile</button></div><div><button class="btn" @click="copyCode">复制</button><button class="btn" @click="download">下载</button></div></div><pre class="generated-code" tabindex="0" :aria-label="codeTab==='manifest'?'生成的 Kubernetes YAML':'生成的 Jenkinsfile'"><code>{{plan[codeTab]}}</code></pre>
    <div class="submit-mode"><button :aria-pressed="publish" @click="publish=true"><OpsIcon name="play" :size="18"/><span><strong>生成并部署</strong><small>创建流水线后立即发布，验证全部副本就绪。</small></span></button><button :aria-pressed="!publish" @click="publish=false"><OpsIcon name="branch" :size="18"/><span><strong>仅生成流水线</strong><small>保存 Jenkins 任务和业务关联，不创建集群资源。</small></span></button></div>
    <label class="confirm-plan"><input v-model="confirmed" type="checkbox" :disabled="!plan.allowed"><span>我已确认业务、命名空间、镜像与资源配置，并了解上述提示。</span></label>
   </template>
  </div>
  <template #footer><template v-if="createdTask"><button class="btn" @click="emit('created');emit('close')">返回应用</button><button v-if="auth.can('page.operations')" class="btn primary" @click="emit('close');router.push({path:'/operations',query:{job:createdTask.jobId}})">查看变更任务</button><button v-else class="btn primary" @click="loadTask">刷新状态</button></template><template v-else><button class="btn" :disabled="busy" @click="step>0?returnToStep(step-1):emit('close')">{{step>0?'上一步':'取消'}}</button><button v-if="step===0" class="btn primary" :disabled="loading||!options" @click="next">配置容器<OpsIcon name="right" :size="15"/></button><button v-else-if="step===1" class="btn primary" :disabled="preview.loading.value" @click="review">{{preview.loading.value?'正在校验 Jenkinsfile…':'生成并预览'}}</button><button v-else class="btn primary" :disabled="busy||!confirmed||!plan?.allowed" @click="submit">{{busy?'正在创建任务…':publish?'创建并部署':'生成流水线'}}</button></template></template>
 </DetailDrawer>
</template>
<style scoped>
.database-config { padding: 18px; margin-top: 24px; border: 1px solid var(--border); border-radius: 10px; }
.database-config h3 { font-size: 15px; margin: 0 0 14px; }
.database-name { max-width: 380px; display: grid; gap: 7px; font-size: 13px; }
.database-url { display: block; margin-block: 9px; font-size: 12px; overflow-wrap: anywhere; }
.database-overrides { margin-top: 12px; font-size: 12px; }
.database-overrides summary { cursor: pointer; }
.database-override { display: flex; align-items: center; gap: 9px 14px; flex-wrap: wrap; margin: 10px 0; }
.database-override span { flex: 1; color: var(--text-2); overflow-wrap: anywhere; }
.environment-defaults {
  margin-top: 20px;
  padding: 14px 16px;
  border: 1px solid var(--border);
  border-radius: 9px;
}
.environment-defaults summary { cursor: pointer; font-size: 13px; font-weight: 600; }
.environment-defaults dl { margin: 12px 0 0; font-size: 12px; }
.environment-defaults dl > div {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(0, 3fr);
  gap: 12px;
  padding: 8px 0;
  border-top: 1px solid var(--border);
  overflow-wrap: anywhere;
}
.environment-defaults dd { margin: 0; color: var(--text-2); }
.access-config{margin-top:28px;padding-top:24px;border-top:1px solid var(--border)}.access-choices{margin-top:16px}.access-choices button:disabled{opacity:.5;cursor:not-allowed}.ingress-config{border:1px solid var(--border);background:var(--bg);border-radius:10px;padding:18px;margin-top:18px}.dns-note{display:flex;align-items:flex-start;gap:10px;border-top:1px solid var(--border);padding-top:16px;margin-top:18px;color:var(--text-2)}.dns-note p{margin:0;min-width:0}.dns-note strong{display:block;font:12px/1.8 ui-monospace,SFMono-Regular,monospace;color:var(--text-1);overflow-wrap:anywhere}.dns-note span{display:block;font-size:11px;line-height:1.8;margin-top:6px}

.creation-status{text-align:center;display:flex;flex-direction:column;align-items:center;gap:14px;padding:18px 0}.creation-status p{font-size:13px;color:var(--text-2);margin:0}.task-message{font-size:13px;color:var(--text-2);line-height:1.9;padding:16px;border:1px solid var(--border);border-radius:9px;background:var(--bg)}.wizard-steps{display:flex;gap:20px;border-bottom:1px solid var(--border);padding-bottom:22px;margin-bottom:24px}.wizard-steps button{display:flex;align-items:center;gap:8px;background:transparent;border:0;color:var(--text-2);font-size:12px;padding:0}.wizard-steps button span{width:25px;height:25px;border:1px solid var(--border);border-radius:50%;display:grid;place-items:center}.wizard-steps button[aria-current=step]{color:var(--text-1);font-weight:600}.wizard-steps button[aria-current=step] span{background:var(--primary);color:var(--on-primary);border-color:var(--primary)}.wizard-content{display:flex;flex-direction:column;gap:24px}.wizard-intro,.review-heading{display:flex;align-items:center;gap:14px}.intro-icon{width:43px;height:43px;border-radius:13px;background:var(--bg);border:1px solid var(--border);display:grid;place-items:center;flex-shrink:0}.wizard-content h3{font-size:15px;margin:0;font-weight:600}.wizard-intro p,.review-heading p{font-size:12px;color:var(--text-2);line-height:1.8;margin:6px 0 0}.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:22px}.form-grid label,.control,.reason-control{display:flex;flex-direction:column;gap:9px;font-size:13px;position:relative;min-width:0}.form-grid small,.control small{font-size:11px;color:var(--text-2);line-height:1.8}.span-2{grid-column:span 2}.required,.optional{font-size:10px;color:var(--text-2);position:absolute;right:0;top:1px}.field{width:100%}.type-options{display:grid;grid-template-columns:1fr 1fr;gap:14px}.type-options>button{display:flex;align-items:center;gap:12px;text-align:left;border:1px solid var(--control-border);border-radius:11px;background:var(--panel);padding:18px;transition:background .18s,border-color .18s}.type-options>button[aria-pressed=true]{border-color:var(--primary);background:var(--bg)}.type-options strong{font-size:14px;font-weight:600}.type-options p{font-size:11px;color:var(--text-2);line-height:1.8;margin:7px 0 0}.choice-mark{border:1px solid var(--control-border);border-radius:50%;width:20px;height:20px;display:grid;place-items:center;margin-left:auto;flex-shrink:0}.type-options>button[aria-pressed=true] .choice-mark{background:var(--primary);color:var(--on-primary);border-color:var(--primary)}.target-summary{display:flex;align-items:center;gap:12px;flex-wrap:wrap;background:var(--bg);border:1px solid var(--border);border-radius:9px;padding:13px 15px;font-size:12px}.target-summary span{color:var(--text-2)}.target-summary code{overflow-wrap:anywhere;white-space:normal;min-width:0;max-width:100%;font-size:11px;background:var(--panel);border:1px solid var(--border);padding:3px 7px;border-radius:5px}.wizard-section{border-top:1px solid var(--border);padding-top:24px}.section-head{display:flex;align-items:center;justify-content:space-between}.section-head .btn{font-size:12px}.section-note,.resources-grid{grid-template-columns:repeat(4,minmax(0,1fr));margin-top:20px}.secondary-fields{margin-top:22px}.option-row{display:flex;justify-content:space-between;align-items:center;gap:15px;font-size:12px;border:1px solid var(--border);border-radius:9px;padding:15px}.option-row label,.confirm-plan{display:flex;align-items:center;gap:9px}.option-row>span{color:var(--text-2);font-size:11px}.review-grid{display:grid;grid-template-columns:1fr 1fr;gap:20px;margin:0;padding:21px;border:1px solid var(--border);border-radius:11px}.review-grid dt{font-size:11px;color:var(--text-2);margin-bottom:9px}.review-grid dd{font-size:13px;margin:0;overflow-wrap:anywhere}.review-warnings{display:flex;gap:10px;background:var(--warn-weak);border:1px solid var(--warn-border);border-radius:10px;padding:14px;color:var(--warn);font-size:12px}.review-warnings ul{margin:0;padding-left:17px;line-height:1.9}.review-warnings svg{flex-shrink:0;margin-top:4px}.code-heading{display:flex;justify-content:space-between;gap:12px;align-items:center}.code-heading .btn{font-size:12px;margin-left:7px}.generated-code{margin:-10px 0 0;border:1px solid var(--control-border);border-radius:10px;background:var(--surface-subtle);color:var(--text-1);padding:20px;font-size:11px;line-height:1.8;max-height:340px;overflow:auto;white-space:pre;tab-size:2}.submit-mode{display:grid;grid-template-columns:1fr 1fr;gap:12px}.submit-mode button{display:flex;gap:12px;align-items:center;padding:17px;border-radius:10px;border:1px solid var(--control-border);background:var(--panel);text-align:left}.submit-mode button[aria-pressed=true]{border-color:var(--primary);background:var(--bg)}.submit-mode strong{display:block;font-size:13px}.submit-mode small{display:block;font-size:11px;color:var(--text-2);line-height:1.7;margin-top:5px}.confirm-plan{font-size:12px;line-height:1.9}.wizard-content input[type=checkbox],.confirm-plan input{width:17px;height:17px;accent-color:var(--primary);flex-shrink:0}.loading-state{padding:30px;text-align:center;color:var(--text-2);font-size:13px}.form-error{margin-bottom:20px}@media(max-width:700px){.form-grid,.type-options,.submit-mode,.review-grid{grid-template-columns:1fr}.span-2{grid-column:auto}.creation-status{text-align:center;display:flex;flex-direction:column;align-items:center;gap:14px;padding:18px 0}.creation-status p{font-size:13px;color:var(--text-2);margin:0}.task-message{font-size:13px;color:var(--text-2);line-height:1.9;padding:16px;border:1px solid var(--border);border-radius:9px;background:var(--bg)}.wizard-steps{gap:10px;justify-content:space-between}.wizard-steps button{font-size:11px;gap:5px}.wizard-steps button span{width:22px;height:22px}.env-row>label:not(:first-child),.resources-grid{grid-template-columns:1fr 1fr}.option-row{align-items:flex-start;flex-direction:column}.code-heading{flex-wrap:wrap}.generated-code{max-height:280px;padding:12px}}
</style>
