<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import WorkloadPowerAction from '../components/pods/WorkloadPowerAction.vue'
import PodInstanceAction from '../components/pods/PodInstanceAction.vue'
import {workloadRuntimeHealth,applyWorkloadPower,applyPodMutation,reconcileRuntimeSnapshot,runtimeRow} from '../utils/podRuntime'
import { ref, computed, onMounted, watch, nextTick } from 'vue'
import { useRouter,useRoute } from 'vue-router'
import { envApi, workloadApi, jenkinsApi, harborApi } from '../api/endpoints'
import type { EnvRow, WorkloadRow, WorkloadDetail, CatalogEntry, JenkinsStatus, JenkinsJob, JenkinsParam, ReleaseStatus, HarborRepo, HarborTag, FailedPodDeleteResult,WorkloadPowerResult } from '../api/types'
import BusinessNavigator from '../components/common/BusinessNavigator.vue'
import ListPager from '../components/common/ListPager.vue'
import { useBusinessStore } from '../stores/business'
import { businessMeta, summarizeBusinesses, pageWindow } from '../utils/business'
import { catalogJob, harborImage,applicationJobBindings } from '../utils/integrations'
import { safeWebUrl } from '../utils/resourceEntries'
import { fmtAge, fmtDateTime, fmtCores, fmtBytes } from '../utils/format'
import { toast } from '../utils/toast'
import { useAuthStore } from '../stores/auth'
import StatusDot from '../components/common/StatusDot.vue'
import EmptyState from '../components/common/EmptyState.vue'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import {applicationDisplayName,applicationMatches} from '../utils/applicationManagement'
import OpsIcon from '../components/common/OpsIcon.vue'
import OpsSelect from '../components/common/OpsSelect.vue'
import { initialJenkinsValues, visibleJenkinsParameters, jenkinsSubmission, invalidJenkinsParameter } from '../utils/jenkinsParams'
import { useScopeStore } from '../stores/scope'
import { useReleaseStore, releaseActive, releaseLabel } from '../stores/releases'
import {appdeployApi, type ApplicationRecord} from '../api/appdeploy'
import {applicationDirectory, partitionApplicationBusinesses, applicationHealth, pendingCreation, creationHealth, historicalFailure, creationFailure, configurationFailure, type ApplicationGroup, type ApplicationInstance} from '../utils/applicationDirectory'
import {usePolling} from '../composables/usePolling'
import {instanceKey,logLocation,releaseParametersForInstance} from '../utils/workspaceUX'
import {looksLikeFrontend} from '../api/frontendBackends'
import {lazyComponent} from '../utils/asyncComponent'

const ApplicationReleaseHistory = lazyComponent(() => import('../components/common/ApplicationReleaseHistory.vue'), { label: '变更记录' })
const LogViewer = lazyComponent(() => import('../components/pods/LogViewer.vue'), { label: '容器日志' })
const ApplicationConfigurationPanel = lazyComponent(() => import('../components/common/ApplicationConfigurationPanel.vue'), { label: '应用配置' })
const ApplicationEnvironmentPanel = lazyComponent(() => import('../components/common/ApplicationEnvironmentPanel.vue'), { label: '环境变量' })
const ApplicationFilesPanel = lazyComponent(() => import('../components/common/ApplicationFilesPanel.vue'), { label: '配置文件' })
const ApplicationKubernetesAccess = lazyComponent(() => import('../components/common/ApplicationKubernetesAccess.vue'), { label: 'Kubernetes 访问' })
const ApplicationResourcesPanel = lazyComponent(() => import('../components/common/ApplicationResourcesPanel.vue'), { label: '资源配置' })
const ApplicationSchedulingPanel = lazyComponent(() => import('../components/common/ApplicationSchedulingPanel.vue'), { label: '调度配置' })
const ApplicationNodePortsPanel = lazyComponent(() => import('../components/common/ApplicationNodePortsPanel.vue'), { label: '端口映射' })
const CreateApplicationDrawer = lazyComponent(() => import('../components/common/CreateApplicationDrawer.vue'), { label: '新建应用', drawer: true })
const ApplicationManagementDrawer = lazyComponent(() => import('../components/common/ApplicationManagementDrawer.vue'), { label: '应用管理', drawer: true })
const ApplicationBusinessDrawer = lazyComponent(() => import('../components/common/ApplicationBusinessDrawer.vue'), { label: '业务分组', drawer: true })
const RollbackDrawer = lazyComponent(() => import('../components/common/RollbackDrawer.vue'), { label: '回滚版本', drawer: true })
const ReleaseControls = lazyComponent(() => import('../components/common/ReleaseControls.vue'), { label: '发布控制' })
const ApplicationDeploymentControls = lazyComponent(() => import('../components/common/ApplicationDeploymentControls.vue'), { label: '部署控制' })
const ApplicationBackendInterfaces = lazyComponent(() => import('../components/common/ApplicationBackendInterfaces.vue'), { label: '后端接口' })

/**
 * 应用与发布（§3.2 + §5.3 集成形态）：
 * 应用按业务浏览；Jenkins 只同步 K8S 发布 Job，使用台账中的明确关联；
 * 发布 = 填写构建参数触发 + 跟踪本次发布状态（排队→构建→终态），不搬构建历史。
 */
const createOpen=ref(false)
const auth = useAuthStore()
const logTarget=ref<{ns:string;pod:string}|null>(null)
const router = useRouter(),route=useRoute()
const scope=useScopeStore(), releases=useReleaseStore()
const query=ref(''), appFilter=ref('all'), loadError=ref('')
const envs = ref<EnvRow[]>([])
const groups = ref<ApplicationGroup[]>([])
const creationRecords=ref<ApplicationRecord[]>([])
const creationDetail=ref<ApplicationGroup|null>(null)
const loading = ref(true)
const business=useBusinessStore()
const catalog=computed(()=>business.index)
const management=ref<ApplicationGroup|null>(null)
const grouping=ref<ApplicationGroup|null>(null)
const canManage=computed(()=>auth.can('catalog.write')||auth.can('applications.rename')||auth.can('applications.delete')||auth.can('applications.migrate'))
function displayName(g:ApplicationGroup){return applicationDisplayName(g,catalog.value)}
function instanceNames(g:ApplicationGroup){return g.instances.map(i=>{const alias=catalog.value[`${i.ns}/${i.wl.kind}/${i.wl.name}`]?.displayName;return alias&&displayName(g)===g.name?`${i.ns} · ${alias}`:i.ns}).join(' / ')}
function managementInstances(g:ApplicationGroup){return g.instances.filter(i=>['deployment','statefulset'].includes(i.wl.kind)&&envs.value.some(e=>e.kind==='business'&&e.namespaces.includes(i.ns)))}
function manageable(g:ApplicationGroup){return canManage.value&&managementInstances(g).length>0}
async function managementUpdated(id?:string){await business.load(true);if(id!==undefined&&scope.businessId)scope.setBusiness(id);await loadApps()}
async function groupingUpdated(id:string){await business.load(true);if(scope.businessId)scope.setBusiness(id);await loadApps()}

const allList=ref(true),page=ref(1)
function instanceBusiness(i:ApplicationInstance){return catalog.value[`${i.ns}/${i.wl.kind}/${i.wl.name}`]?.businessGroup||i.creation?.business||business.group(i.ns,i.wl.kind,i.wl.name)}
function groupBusiness(g:ApplicationGroup){return g.instances[0]?instanceBusiness(g.instances[0]):'unassigned'}
const summaries=computed(()=>summarizeBusinesses(scopedGroups.value,groupBusiness,g=>healthOf(g).sev==='danger',g=>fullyLinked(g)))
const groupRows=computed(()=>scopedGroups.value.filter(g=>!scope.businessId||groupBusiness(g)===scope.businessId))
const showList=computed(()=>!!scope.businessId||allList.value||!!query.value.trim()||appFilter.value!=='all')
const appPage=computed(()=>pageWindow(filteredGroups.value,page.value))
function businessOverview(){scope.setBusiness('');allList.value=false;query.value='';appFilter.value='all'}
watch([()=>scope.businessId,()=>scope.envId,query,appFilter],()=>{page.value=1})

const jkStatus = ref<JenkinsStatus | null>(null)
const jkJobs = ref<JenkinsJob[]>([])
const jenkinsError=ref('')
const jenkinsURL=computed(()=>safeWebUrl(jkStatus.value?.url||''))

// Shared registry browser; application repositories come from exact running image paths.
const harborOn=ref(false),harborURL=ref(''),harborError=ref(''),harborOpen=ref(false)
const harborProjects=ref<{name:string;project_id:number}[]>([]),harborRepo=ref('')
const harborRepos=ref<HarborRepo[]>([]),harborTagRepo=ref(''),harborTags=ref<HarborTag[]>([]),harborBusy=ref(false)
let harborRequest=0,loadedHarborRepo='',loadedTagRepo=''
async function loadHarborStatus(){
 if(!auth.can('jenkins.read'))return
  harborError.value=''
  try{const d=await harborApi.status();harborOn.value=d.enabled;harborURL.value=safeWebUrl(d.url)
    if(d.enabled){harborProjects.value=await harborApi.projects();if(!harborRepo.value)harborRepo.value=harborProjects.value[0]?.name||''}
  }catch(e){harborError.value=(e as Error).message}
}
async function loadHarborRepositories(project=harborRepo.value,{refreshStatus=false}={}){
  if(harborBusy.value)return
  harborTagRepo.value='';harborTags.value=[]
  const sameProject=!!project&&project===loadedHarborRepo
  const previousRepos=sameProject?harborRepos.value:[]
  if(!sameProject)harborRepos.value=[]
  const request=++harborRequest;harborBusy.value=true;harborError.value=''
  try{
    if(refreshStatus||!harborOn.value||!harborProjects.value.length){
      await loadHarborStatus()
      if(request!==harborRequest)return
      if(harborError.value){if(sameProject)harborRepos.value=previousRepos;return}
    }
    const targetRepo=project||harborRepo.value
    if(targetRepo){
      const repos=await harborApi.repositories(targetRepo)
      if(request!==harborRequest)return
      harborRepos.value=repos;loadedHarborRepo=targetRepo
    }
  }catch(e){if(request===harborRequest){harborError.value=(e as Error).message;if(sameProject)harborRepos.value=previousRepos}}
  finally{if(request===harborRequest)harborBusy.value=false}
}
function openHarbor(){
  harborOpen.value=true
  void loadHarborRepositories(harborRepo.value,{refreshStatus:!harborProjects.value.length||!harborOn.value})
}
async function loadTags(repo:string){
  if(harborBusy.value)return
  const sameTagRepo=repo===loadedTagRepo
  const previousTags=sameTagRepo?harborTags.value:[]
  harborTagRepo.value=repo
  if(!sameTagRepo)harborTags.value=[]
  const request=++harborRequest;harborBusy.value=true;harborError.value=''
  try{const tags=await harborApi.tags(repo);if(request===harborRequest){harborTags.value=tags;loadedTagRepo=repo}}
  catch(e){if(request===harborRequest){harborError.value=(e as Error).message;if(sameTagRepo)harborTags.value=previousTags}}
  finally{if(request===harborRequest)harborBusy.value=false}
}

// 应用详情
type DetailTabId = 'flow' | 'run' | 'backends' | 'metrics' | 'config' | 'environment' | 'quotas' | 'scheduling' | 'nodeports' | 'changes' | 'images'
const selected = ref<ApplicationGroup | null>(null)
const detailTab = ref<DetailTabId>('run')
const configurationSection=ref<'files'|'manifests'|'kubernetes'|'nacos'>('files')
const activeInstanceKey=ref(''),detailLoading=ref(false),detailRefreshing=ref(false),detailError=ref(''),detailUpdatedAt=ref('')
const selectedInstance=computed(()=>selected.value?.instances.find(i=>instanceKey(i)===activeInstanceKey.value)||selected.value?.instances[0])
const frontendInstance=computed(()=>selectedInstance.value&&looksLikeFrontend(selectedInstance.value.wl.name,selectedInstance.value.wl.images,selectedInstance.value.wl.labels))
const detailTabs=computed(()=>{
  const items:{id:DetailTabId;label:string}[]=[{id:'run',label:'运行状态'},{id:'quotas',label:'资源配置'},{id:'scheduling',label:'调度'}]
  if(selectedInstance.value&&['deployment','statefulset'].includes(selectedInstance.value.wl.kind))items.push({id:'nodeports',label:'端口映射'})
  if(auth.can('config.read'))items.push({id:'environment',label:'环境变量'})
  if(frontendInstance.value)items.push({id:'backends',label:'后端接口'})
  items.push({id:'flow',label:'作业全流程'},{id:'metrics',label:'指标'})
  if(auth.can('config.read'))items.push({id:'config',label:'配置与清单'})
  if(auth.can('page.operations')||auth.can('jenkins.read'))items.push({id:'changes',label:'变更记录'})
  if(auth.can('jenkins.read'))items.push({id:'images',label:'镜像仓库'})
  return items
})
function detailTabKey(e:KeyboardEvent){
  if(!['ArrowLeft','ArrowRight','Home','End'].includes(e.key))return
  const items=detailTabs.value
  if(!items.length)return
  e.preventDefault()
  const i=Math.max(0,items.findIndex(t=>t.id===detailTab.value))
  const index=e.key==='Home'?0:e.key==='End'?items.length-1:(i+(e.key==='ArrowRight'?1:-1)+items.length)%items.length
  const next=items[index]!
  detailTab.value=next.id
  document.getElementById('app-detail-tab-'+next.id)?.focus()
}
watch(detailTabs,items=>{if(!items.some(t=>t.id===detailTab.value))detailTab.value='run'})
let detailRequest=0
const detailData = ref<WorkloadDetail | null>(null)

// 发布参数由当前 Jenkins 任务定义提供，提交前独立核对。
const rollbackOpen=ref(false)
const releaseInstance=ref<ApplicationInstance|null>(null)
const releaseOpen=ref(false), releaseJob=ref<JenkinsJob|null>(null), releaseSource=ref(''),releaseBranchSource=ref(''), releaseApp=ref('')
const releaseParams=ref<JenkinsParam[]>([]), releaseValues=ref<Record<string,string>>({})
const releaseReady=ref(false)
const releaseReasonInput=ref<HTMLTextAreaElement|null>(null)
const releaseLoading=ref(false), releaseError=ref(''), releaseReview=ref(false), releaseConfirmed=ref(false), releaseReason=ref(''), submitting=ref(false)
const releaseTargets=computed(()=>Object.values(catalog.value).filter(e=>e.jenkinsJob===releaseJob.value?.name&&(!(releaseValues.value.TEST_ENV||releaseValues.value.TARGET_ENV)||e.namespace===(releaseValues.value.TEST_ENV||releaseValues.value.TARGET_ENV))))
const releaseNamespace=computed(()=>releaseValues.value.TEST_ENV||releaseValues.value.TARGET_ENV||[...new Set(releaseTargets.value.map(e=>e.namespace))].join('、')||'任务指定环境')
const currentRelease=computed(()=>releaseJob.value?releases.latest(releaseJob.value.name):undefined)
const releasePhase=computed(()=>currentRelease.value?.status || null)
const releasing=computed(()=>submitting.value || !!currentRelease.value&&releaseActive(currentRelease.value))
let releaseRequest=0
const sourceActions:Record<string,string>={BUILD_AND_DEPLOY:'从 Git 构建并发布',BUILD_IMAGE_ONLY:'仅构建并推送镜像',DEPLOY_EXISTING_IMAGE:'发布已有镜像'}
const paramLabels:Record<string,string>={FRONTEND_NODE_VERSION:'Node.js 版本',ACTION:'作业方式',GIT_BRANCH:'代码分支',SECONDARY_BRANCH:'关联代码分支',BASELINE_VERSION:'基线镜像版本',mode:'发布模式',TEST_ENV:'目标环境',TARGET_ENV:'目标环境',BRANCH:'代码分支',IMAGE_VERSION:'镜像版本',IMAGE_REFERENCE:'完整镜像版本',REPLICAS:'副本数量'}
const rollbackMode=computed(()=>releaseValues.value.mode==='rollback')
const visibleReleaseParams=computed(()=>visibleJenkinsParameters(releaseParams.value,releaseValues.value))
const reviewParams=computed(()=>Object.fromEntries(visibleReleaseParams.value.map(p=>[p.name,releaseValues.value[p.name]||''])))
const submittedParams=computed(()=>jenkinsSubmission(releaseParams.value,releaseValues.value))
const scopedGroups=computed(()=>partitionApplicationBusinesses(groups.value,instanceBusiness).map(g=>({...g,instances:g.instances.filter(i=>!scope.envId||i.env===scope.envId)})).filter(g=>g.instances.length))
const attentionCount=computed(()=>groupRows.value.filter(g=>healthOf(g).sev==='danger').length)
const healthyCount=computed(()=>groupRows.value.filter(g=>healthOf(g).sev==='ok').length)
const filteredGroups=computed(()=>groupRows.value.filter(g=>applicationMatches(g,catalog.value,query.value)&&(appFilter.value==='all'||(appFilter.value==='attention'?healthOf(g).sev==='danger':healthOf(g).sev==='ok'))).sort((a,b)=>(healthOf(a).sev==='danger'?0:1)-(healthOf(b).sev==='danger'?0:1)||a.name.localeCompare(b.name)))
function replicaSummary(g:{instances:{wl:WorkloadRow}[]}){return g.instances.reduce((v,i)=>({ready:v.ready+i.wl.ready,total:v.total+i.wl.desired}),{ready:0,total:0})}
function versionOf(g:{instances:{wl:WorkloadRow}[]}){const images=[...new Set(g.instances.flatMap(i=>i.wl.images))];return images.map(i=>i.split('/').at(-1)).join(' · ')||(g.instances.some(i=>'runtime' in i)?'尚未部署':'—')}

const refreshing=ref(false)
let appRequestRunning=false
async function loadApps(opts:{silent?:boolean}={}) {
  if(appRequestRunning)return
  appRequestRunning=true
  if(!opts.silent){refreshing.value=true;if(!groups.value.length)loading.value=true}
  loadError.value = ''
  try {
    envs.value = await envApi.list()
    await business.load(true)
    try{creationRecords.value=await appdeployApi.records()}catch{loadError.value='应用创建记录加载失败，请刷新重试。'}
    const businessEnvs=envs.value.filter(e=>e.kind!=='system')
    const instances:ApplicationInstance[]=[], namespaces=new Map<string,string>(), unavailable=new Set<string>()
    for (const e of businessEnvs) {
      for (const n of e.namespaces) {
        if(namespaces.has(n))continue
        namespaces.set(n,e.id)
        let wls: WorkloadRow[] = []
        try {
          wls = await workloadApi.list(n, 'all')
        } catch { loadError.value = '部分命名空间加载失败，当前应用目录可能不完整。';unavailable.add(n); continue }
        for (const w of wls) {
          const current=detailData.value
          const wl=current&&current.namespace===n&&current.kind===w.kind&&current.name===w.name&&current.uid===w.uid?runtimeRow(current):w
          instances.push({ env:e.id,ns:n,wl })
        }
      }
    }
    groups.value = applicationDirectory(instances,creationRecords.value,namespaces,unavailable)
  } catch(e) { loadError.value=(e as Error).message } finally {
    loading.value = false
    refreshing.value = false
    appRequestRunning=false
  }
}

async function loadJenkins() {
  if(!auth.can('jenkins.read'))return
  jenkinsError.value=''
  try {
    jkStatus.value = await jenkinsApi.status()
    if (jkStatus.value.enabled) {
      jkJobs.value = await jenkinsApi.jobs()
    }
  } catch(e) { jenkinsError.value=(e as Error).message; jkJobs.value=[] }
}

onMounted(() => {
  void loadApps()
  void loadJenkins()
  void loadHarborStatus()
})
usePolling(async()=>{await Promise.all([loadApps({silent:true}),loadJenkins()]);if(selected.value)await loadApplicationDetail({quiet:true})},{immediate:false})
watch(scopedGroups,()=>{
  if(selected.value)selected.value=scopedGroups.value.find(g=>g.key===selected.value!.key)||null
  if(!creationDetail.value)return
  const current=scopedGroups.value.find(g=>g.key===creationDetail.value!.key)
  if(current&&pendingCreation(current)){creationDetail.value=current;return}
  creationDetail.value=null
  if(current)void openApp(current)
})

// 应用发布目标仅使用服务台账中的明确关联。

function jobForApp(appName:string|ApplicationGroup,instance?:ApplicationInstance):{job:JenkinsJob;source:string}|null{
  const instances=instance?[instance]:(typeof appName==='string'?scopedGroups.value.find(g=>g.name===appName)?.instances:appName.instances)||[]
  const configured=instances.map(i=>catalog.value[`${i.ns}/${i.wl.kind}/${i.wl.name}`]?.jenkinsJob||'')
  if(!configured.length||configured.some(v=>!v)||new Set(configured).size!==1)return null
  const job=catalogJob(jkJobs.value,configured[0]!)
  return job?{job,source:'服务台账关联'}:null
}

function bindingsFor(g:ApplicationGroup){return applicationJobBindings(jkJobs.value,catalog.value,g.instances)}
function fullyLinked(g:ApplicationGroup){const links=bindingsFor(g);return links.length>0&&links.every(link=>!!link.job)}
function jobBindingsTitle(g:ApplicationGroup){return bindingsFor(g).map(link=>link.namespace+' → '+(link.job?.name||'未关联')).join('\n')}
const linkedCount = computed(() => groupRows.value.filter(fullyLinked).length)

function badgeStyle(appName: string): Record<string, string> {
  const sev = releaseBadge(appName)?.sev
  const bg = sev === 'ok' ? 'var(--ok-weak)' : sev === 'danger' ? 'var(--danger-weak)' : sev === 'warning' ? 'var(--warn-weak)' : 'var(--unknown-weak)'
  return { background: bg }
}

function releaseBadge(appName: string|ApplicationGroup,instance?:ApplicationInstance): { sev: string; text: string } | null {
  const link = jobForApp(appName,instance)
  if (!link) {
    const group=typeof appName==='string'?scopedGroups.value.find(g=>g.name===appName):appName
    if(group&&!instance){const links=bindingsFor(group),count=links.filter(link=>link.job).length;if(count)return {sev:count===links.length?'unknown':'warning',text:count===links.length?`${count} 个环境已关联`:`已关联 ${count} / ${links.length} 个环境`}}
    return null
  }
  const lb = link.job.lastBuild
  if (!lb) return { sev: 'unknown', text: '未发布' }
  if (lb.building || link.job.status === '构建中') return { sev: 'warning', text: '构建中' }
  if (lb.result === 'SUCCESS') return { sev: 'ok', text: '构建成功 #' + lb.number }
  if (lb.result) return { sev: 'danger', text: '失败 #' + lb.number }
  return { sev: 'unknown', text: '未发布' }
}

// ---------- 发布 ----------

function canPublishInstance(i:ApplicationInstance,permission='jenkins.trigger'){return auth.canIn(permission,i.ns,instanceBusiness(i),i.wl.applicationType||'unknown')}
function canReleaseInstance(i?:ApplicationInstance){return !!i&&(canPublishInstance(i)||canPublishInstance(i,'jenkins.rollback'))}
function canReleaseGroup(g:ApplicationGroup){return g.instances.some(i=>canReleaseInstance(i))}
async function openRelease(app:string|ApplicationGroup,instance?:ApplicationInstance){
  const appName=typeof app==='string'?app:app.name
  const group=typeof app==='string'?scopedGroups.value.find(g=>g.name===appName):app
  if(!instance&&group&&group.instances.length>1){void openApp(group);toast('请在应用详情核对目标环境，再点击发布。','ok');return}
  const target=instance||group?.instances[0]
  if(!canReleaseInstance(target)){toast('当前环境的此应用没有发布或回滚权限。','error');return}
  const link=jobForApp(appName,target)
  if(!link){toast('该应用尚未关联 Jenkins 任务，请先在业务台账中配置。','error');return}
  const request=++releaseRequest
  releaseApp.value=appName;releaseJob.value=link.job;releaseSource.value=link.source;releaseInstance.value=target||null
  releaseBranchSource.value='';releaseValues.value={};releaseParams.value=[];releaseError.value='';releaseReason.value='';releaseReview.value=false;releaseConfirmed.value=false
  if(!target||!canPublishInstance(target)){if(target&&canPublishInstance(target,'jenkins.rollback'))rollbackOpen.value=true;return}
  releaseOpen.value=true;releaseLoading.value=true;releaseReady.value=false
  try{const [d,context]=await Promise.all([jenkinsApi.params(link.job.name),jenkinsApi.releaseContext(link.job.name,target?.ns||'').catch(()=>({parameters:{},source:'defaults'}))]);if(request!==releaseRequest)return
    const definitions=releaseParametersForInstance(d.params||[],target?.ns||'')
    if(definitions.unsupportedParameter){releaseError.value='此发布任务不支持 '+target!.ns+'，请先核对该环境实例关联的 Jenkins 任务。';return}
    const hasEnvironment=definitions.params.some(p=>['TEST_ENV','TARGET_ENV'].includes(p.name))
    if(target&&!hasEnvironment&&Object.values(catalog.value).some(e=>e.jenkinsJob===link.job.name&&e.namespace!==target.ns)){releaseError.value='此任务关联多个环境且没有环境参数，请先拆分发布任务或增加目标环境参数。';return}
    releaseParams.value=definitions.params
    releaseValues.value=initialJenkinsValues(releaseParams.value,target?.ns||scope.envId,context.parameters);releaseReady.value=true;if(context.source!=='defaults')releaseBranchSource.value=Object.entries(context.parameters).map(([key,value])=>key+': '+value).join(' · ')
  }catch(e){if(request===releaseRequest)releaseError.value=(e as Error).message}finally{if(request===releaseRequest)releaseLoading.value=false}
}
function validateRelease(){
  releaseError.value=''
  const invalid=invalidJenkinsParameter(releaseParams.value,releaseValues.value)
  if(invalid){releaseError.value='请'+(invalid.choices?.length?'选择':'填写')+' '+(paramLabels[invalid.name]||invalid.name)+'（'+invalid.name+'）。';return false}
  if(!releaseReason.value.trim()){releaseError.value='请填写本次变更的原因。';return false}
  return true
}
function reviewRelease(){if(validateRelease()){releaseReview.value=true;releaseConfirmed.value=false}}
function prepareRepublish(){releaseReview.value=false;releaseConfirmed.value=false;releaseError.value='';if(!releaseOpen.value)releaseOpen.value=true;void nextTick(()=>releaseReasonInput.value?.focus())}
watch([()=>route.query.publishJob,()=>route.query.ns,groups,jkJobs],()=>{
 const job=String(route.query.publishJob||''),ns=String(route.query.ns||'');if(!job)return
 for(const g of groups.value){const instance=g.instances.find(i=>(!ns||i.ns===ns)&&jobForApp(g.name,i)?.job.name===job);if(instance){scope.set(instance.env);scope.setBusiness(groupBusiness(g));void openRelease(g,instance);const q={...route.query};delete q.publishJob;void router.replace({path:'/applications',query:q});return}}
})
async function submitRelease(){
  if(!releaseJob.value||releasing.value||releaseLoading.value||!releaseReview.value||!validateRelease())return
  if(!releaseConfirmed.value){releaseError.value='请先确认目标环境和构建参数。';return}
  submitting.value=true
  const namespaces=[...new Set(releaseTargets.value.map(e=>e.namespace))]
  try{await releases.trigger(releaseApp.value,releaseJob.value.name,{...submittedParams.value},releaseReason.value.trim(),namespaces.length===1?namespaces[0]:'');releaseReview.value=false;toast('任务已提交，可在变更任务中持续跟踪。','ok');void loadJenkins()}
  catch(e){releaseError.value=(e as Error).message}finally{submitting.value=false}
}

// ---------- 详情 ----------

const healthOf=applicationHealth

type AppImage={repo:string;current:string[];tags:HarborTag[];error:string}
const appImages=ref<AppImage[]>([]),appImagesLoading=ref(false)
let imageRequest=0
async function loadAppImages(g: { name:string; instances:{env:string;ns:string;wl:WorkloadRow}[] }){
  const request=++imageRequest;appImages.value=[];appImagesLoading.value=false
  if(!harborOn.value||!harborURL.value)return
  const images=g.instances.flatMap(i=>i.wl.images.map(image=>harborImage(image,harborURL.value))).filter(i=>i!==null)
  const repos=[...new Set(images.map(i=>i.repo))];appImagesLoading.value=true
  const result=await Promise.all(repos.map(async repo=>{
    const current=[...new Set(images.filter(i=>i.repo===repo).map(i=>i.digest||i.tag))]
    try{return {repo,current,tags:await harborApi.tags(repo),error:''}}
    catch(e){return {repo,current,tags:[],error:(e as Error).message}}
  }))
  if(request===imageRequest){appImages.value=result;appImagesLoading.value=false}
}
watch([selected,harborURL,harborOn],()=>{if(selected.value)void loadAppImages(selected.value);else{imageRequest++;appImages.value=[]}})
function runningTag(row:AppImage,tag:HarborTag){return row.current.includes(tag.tag)||row.current.includes(tag.digest)}

function openApp(g: ApplicationGroup) {
  if(pendingCreation(g)){creationDetail.value=g;return}
  selected.value=g;detailTab.value='run'
  const preferred=g.instances.find(i=>i.env===scope.envId)||g.instances[0]
  activeInstanceKey.value=preferred?instanceKey(preferred):''
}
function acceptRuntime(data:WorkloadDetail){
  data=reconcileRuntimeSnapshot(data,detailData.value)
  detailData.value=data;detailError.value='';detailUpdatedAt.value=new Date().toLocaleTimeString('zh-CN',{hour12:false})
  groups.value=groups.value.map(g=>({...g,instances:g.instances.map(i=>i.ns===data.namespace&&i.wl.kind===data.kind&&i.wl.name===data.name?{...i,wl:runtimeRow(data)}:i)}))
}
async function loadApplicationDetail(opts:{quiet?:boolean}={}){
  const request=++detailRequest,instance=selectedInstance.value,app=selected.value
  const same=detailData.value&&instance&&detailData.value.namespace===instance.ns&&detailData.value.kind===instance.wl.kind&&detailData.value.name===instance.wl.name
  if(!opts.quiet||!same){detailData.value=null;detailUpdatedAt.value=''}
  detailError.value=''
  if(!instance||!app){detailLoading.value=false;detailRefreshing.value=false;return}
  detailLoading.value=!detailData.value;detailRefreshing.value=true
  try {
    const data=await workloadApi.detail(instance.ns,instance.wl.kind,instance.wl.name,{fresh:true})
    if(request===detailRequest)acceptRuntime(data)
  } catch(e) {
    if(request===detailRequest)detailError.value='运行状态读取失败：'+(e as Error).message
  } finally {
    if(request===detailRequest){detailLoading.value=false;detailRefreshing.value=false}
  }
}
function podDeleted(result:FailedPodDeleteResult,previous:WorkloadDetail){
  if(detailData.value?.uid!==previous.uid||detailData.value?.namespace!==previous.namespace||detailData.value?.name!==previous.name)return
  detailRequest++;detailLoading.value=false;detailRefreshing.value=false
  acceptRuntime(applyPodMutation(previous,result))
  if(result.warning)detailError.value=result.warning
}
watch(()=>selectedInstance.value?instanceKey(selectedInstance.value):'',()=>void loadApplicationDetail(),{immediate:true})
function inspectLogs(namespace:string,pod:string){
 if(!pod&&auth.can('page.observability')){
  const instance=selectedInstance.value
  const target={namespace,pod,kind:instance?.wl.kind,name:instance?.wl.name,environment:instance?.env||scope.envId,business:selected.value?groupBusiness(selected.value):scope.businessId}
  void router.push(logLocation(target))
 }else logTarget.value={ns:namespace,pod}
}
function inspectApplication(){const instance=selectedInstance.value;if(!instance)return;void router.push({path:'/observability',query:{tab:'applications',ns:instance.ns,name:instance.wl.name,serviceKey:instanceKey(instance),environment:instance.env,business:selected.value?groupBusiness(selected.value):scope.businessId}})}
function openNodePortDirectory(nodePort:number){
  const instance=selectedInstance.value
  if(!instance||!selected.value)return
  scope.set(instance.env)
  scope.setBusiness(groupBusiness(selected.value))
  void router.push({path:'/entries',query:{ns:instance.ns,q:String(nodePort)}})
}
const catOfSelected=computed(()=>{const instance=selectedInstance.value;return instance?catalog.value[instanceKey(instance)]||null:null})
const jkOfSelected=computed(()=>selected.value?jobForApp(selected.value,selectedInstance.value):null)

const aggMetrics = computed(() => {
  const pods = detailData.value?.pods ?? []
  return {
    cpu: pods.reduce((s, p) => s + (p.cpuMilli ?? 0), 0),
    mem: pods.reduce((s, p) => s + (p.memBytes ?? 0), 0),
    restarts: pods.reduce((s, p) => s + p.restartCount, 0),
    count: pods.length,
  }
})

function registryTime(value?:string){return value&&!value.startsWith('0001-')?fmtDateTime(value):'—'}

const kindsZh: Record<string, string> = { deployment: 'Deploy', statefulset: 'STS' }

function powerChanged(result:WorkloadPowerResult,previous:WorkloadDetail){
 if(detailData.value?.uid!==previous.uid||detailData.value?.namespace!==previous.namespace||detailData.value?.name!==previous.name)return
 detailRequest++;detailLoading.value=false;detailRefreshing.value=false
 acceptRuntime(applyWorkloadPower(previous,result))
 if(result.warning)detailError.value=result.warning
}
</script>

<template>
  <div class="page-container">
    <div class="page-heading"><div><h1>应用与发布</h1><p>{{scope.businessId?businessMeta(scope.businessId).name:'全部业务'}} · {{groupRows.length}} 个应用 · {{attentionCount}} 个需要关注 · {{envs.find(e=>e.id===scope.envId)?.name || '全部业务环境'}}</p></div><div class="heading-actions"><button v-if="auth.can('applications.create')" class="btn primary" @click="createOpen=true"><OpsIcon name="plus" :size="15"/>新建应用</button><button class="btn" :disabled="loading || refreshing" @click="loadApps();loadJenkins()"><OpsIcon name="refresh" :size="15" :class="{'is-spinning':loading || refreshing}" />刷新应用</button></div></div>
    <div v-if="loadError" class="inline-note error-note"><span>{{loadError}}</span><button class="btn" :disabled="loading || refreshing" @click="loadApps();loadJenkins()">重试</button></div>
    <div v-if="auth.can('jenkins.read')" class="integration-strip"><div><OpsIcon name="branch" :size="18" /><span><strong>Jenkins</strong><small>{{jenkinsError?'连接失败':jkStatus?.enabled?`${jkJobs.length} 个发布任务 · ${linkedCount} 个应用已关联`:'未配置'}}</small></span><a v-if="jenkinsURL" class="btn" :href="jenkinsURL" target="_blank" rel="noopener noreferrer">控制台<OpsIcon name="external" :size="14" /></a></div><div><OpsIcon name="box" :size="18" /><span><strong>Harbor 镜像仓库</strong><small>{{harborError?'读取失败':harborOn?`${harborProjects.length} 个项目 · 按运行镜像关联`:'未配置'}}</small></span><button class="btn" :disabled="!harborOn || harborBusy" @click="openHarbor">浏览镜像</button><a v-if="harborURL" class="btn" :href="harborURL" target="_blank" rel="noopener noreferrer" aria-label="打开 Harbor 控制台"><OpsIcon name="external" :size="14" /></a></div></div>
    <div v-if="jenkinsError||harborError" class="inline-note error-note">{{jenkinsError||harborError}}<button class="btn" @click="loadJenkins();loadHarborStatus()">重新连接</button></div>
    <div class="toolbar"><div class="segmented" aria-label="应用状态筛选"><button :aria-pressed="appFilter==='all'" @click="appFilter='all'">全部 {{groupRows.length}}</button><button :aria-pressed="appFilter==='attention'" @click="appFilter='attention'">需关注 {{attentionCount}}</button><button :aria-pressed="appFilter==='healthy'" @click="appFilter='healthy'">正常 {{healthyCount}}</button></div><SearchField class="search-field" v-model="query" label="搜索应用名称" placeholder="搜索业务名称或资源标识"/></div>
    <BusinessNavigator v-model="scope.businessId" :summaries="summaries" :expanded="!showList" :loading="loading" :error="business.error" @retry="business.load(true)" @overview="businessOverview" @all="scope.setBusiness('');allList=true" />
    <template v-if="showList">
    <div v-if="loading && !groups.length" class="panel loading-block"><div v-for="n in 6" :key="n" class="skeleton"></div></div>
    <div v-else-if="groups.length || !loadError" class="table-wrap app-table"><table class="data"><thead><tr><th>应用</th><th>运行状态</th><th>就绪副本</th><th>当前镜像</th><th>最近构建</th><th>操作</th></tr></thead><tbody><tr v-for="g in appPage.items" :key="g.key||g.name"><td><button class="app-name" @click="openApp(g)"><span class="app-symbol"><OpsIcon name="box" :size="18" /></span><span>{{displayName(g)}}<small v-if="displayName(g)!==g.name" class="resource-id">{{g.name}}</small><small>{{instanceNames(g)}}</small></span></button><div v-if="!scope.businessId||auth.can('catalog.write')" class="application-ownership"><span>{{businessMeta(groupBusiness(g)).name}}</span><button v-if="auth.can('catalog.write')" class="group-edit" :aria-label="`调整 ${displayName(g)} 分组`" @click="grouping=g"><OpsIcon name="edit" :size="11"/>调整分组</button></div></td><td><StatusDot :severity="healthOf(g).sev" :label="healthOf(g).text" /><span v-if="creationFailure(g)" class="history-note">{{creationFailure(g)!.namespace}} · {{historicalFailure(g)?.jobId===creationFailure(g)!.jobId?'历史创建失败':'创建任务失败'}}<button v-if="auth.can('page.operations')" class="history-link" aria-label="查看创建失败任务" @click="router.push({path:'/operations',query:{job:creationFailure(g)!.jobId}})">查看记录<OpsIcon name="right" :size="12"/></button></span><span v-if="configurationFailure(g)" class="history-note">上次配置更新失败<button v-if="auth.can('page.operations')" class="history-link" aria-label="查看上次配置更新任务" @click="router.push({path:'/operations',query:{job:configurationFailure(g)!.jobId}})">查看任务<OpsIcon name="right" :size="12"/></button></span></td><td><span v-if="pendingCreation(g)" class="text-2">—</span><template v-else>{{replicaSummary(g).ready}} <span class="text-2">/ {{replicaSummary(g).total}}</span></template></td><td class="image-cell"><span :title="versionOf(g)">{{versionOf(g)}}</span></td><td><StatusDot v-if="releaseBadge(g)" :severity="releaseBadge(g)!.sev" :label="releaseBadge(g)!.text" :title="jobBindingsTitle(g)" /><span v-else class="text-2">未关联</span></td><td class="app-actions"><button v-if="manageable(g)" class="btn" @click="management=g" :aria-label="`管理 ${displayName(g)}`"><OpsIcon name="edit" :size="13"/>管理</button><button class="btn" @click="openApp(g)">查看详情</button><button v-if="!pendingCreation(g)&&canReleaseGroup(g)&&(jobForApp(g)||g.instances.some(i=>jobForApp(g.name,i)))" class="btn" @click="openRelease(g)"><OpsIcon name="play" :size="13" />{{g.instances.length>1?'选择环境':canPublishInstance(g.instances[0]!)?'发布':'回滚'}}</button></td></tr><tr v-if="!filteredGroups.length"><td colspan="6"><EmptyState title="没有匹配的业务应用" desc="调整环境、名称或状态筛选后重试。" /><button v-if="query||appFilter!=='all'" class="btn" @click="query='';appFilter='all'">清除筛选</button></td></tr></tbody></table><div class="table-foot"><span>{{filteredGroups.length}} 个应用</span><span>{{jkStatus?.enabled?'Jenkins · '+linkedCount+' 个应用已关联':'Jenkins 未配置'}}</span></div></div>

    <ListPager v-model:page="page" :total="filteredGroups.length" />
    </template>

    <ApplicationManagementDrawer v-if="management" :instances="managementInstances(management)" @close="management=null" @updated="managementUpdated"/>
    <ApplicationBusinessDrawer v-if="grouping" :instances="grouping.instances" @close="grouping=null" @updated="groupingUpdated"/>
    <CreateApplicationDrawer v-if="createOpen" @close="createOpen=false" @created="loadApps();loadJenkins()"/>
    <DetailDrawer :open="!!creationDetail" :title="creationDetail?displayName(creationDetail):''" subtitle="应用创建记录 · 尚未确认集群工作负载" wide @close="creationDetail=null">
      <template v-if="creationDetail">
        <section v-for="i in creationDetail.instances.filter(i=>i.runtime)" :key="`${i.ns}/${i.wl.kind}/${i.wl.name}`" class="panel creation-status">
          <div class="creation-status-heading"><h3>{{i.ns}} · {{businessMeta(groupBusiness(creationDetail)).name}}</h3><StatusDot :severity="creationHealth(i)!.sev" :label="creationHealth(i)!.text"/></div>
          <p class="text-2">{{i.runtime==='unavailable'?'暂时无法读取该命名空间，请刷新后核对运行状态。':'应用已登记；集群中尚无对应工作负载，创建记录会持续保留。'}}</p>
          <div class="kv"><span class="text-2">创建时间</span><b>{{fmtDateTime(i.creation!.createdAt)}}</b></div>
          <div class="kv"><span class="text-2">最近结果</span><span>{{i.creation?.result||'等待任务更新'}}</span></div>
          <div class="kv"><span class="text-2">发布流水线</span><code>{{i.creation?.jenkinsJob||'尚未生成'}}</code></div>
          <div class="creation-status-actions"><button v-if="manageable(creationDetail)" class="btn" @click="management={name:creationDetail.name,instances:[i]}"><OpsIcon name="edit" :size="14"/>管理应用</button>
            <button v-if="canPublishInstance(i)&&jobForApp(creationDetail.name)" class="btn primary" :disabled="['created','preflight','executing','verifying','cancelling'].includes(i.creation?.state||'')" @click="openRelease(creationDetail,i)"><OpsIcon name="play" :size="15"/>{{i.creation?.state==='cancelled'?'重新发布':'首次发布'}}</button>
            <button v-if="auth.can('page.operations')" class="btn primary" @click="creationDetail=null;router.push({path:'/operations',query:{job:i.creation!.jobId}})"><OpsIcon name="list" :size="15"/>查看创建任务</button>
            <a v-if="jobForApp(creationDetail.name)&&safeWebUrl(jobForApp(creationDetail.name)!.job.url)" class="btn" :href="safeWebUrl(jobForApp(creationDetail.name)!.job.url)" target="_blank" rel="noopener noreferrer">打开 Jenkins<OpsIcon name="external" :size="14"/></a>
          </div>
          <ApplicationDeploymentControls v-if="i.creation" :job-id="i.creation.jobId" :state="i.creation.state" @updated="loadApps();loadJenkins()"/>
          <p v-if="i.creation?.state==='failed_execute'||i.creation?.state==='failed_preflight'" class="text-2">修复构建问题后，可在创建任务中使用当前配置重试，无需再次新建应用。</p>
        </section>
        <ApplicationConfigurationPanel :instances="creationDetail.instances" @updated="loadApps();loadJenkins()"/>
      </template>
    </DetailDrawer>
    <DetailDrawer :open="!!logTarget" title="容器日志" :subtitle="logTarget?.pod" fullscreen @close="logTarget=null"><LogViewer v-if="logTarget" :ns="logTarget.ns" :pod="logTarget.pod" workspace/></DetailDrawer>
    <!-- 应用详情 -->
    <DetailDrawer :open="!!selected" :title="selected?displayName(selected):''" :subtitle="selected ? `${businessMeta(groupBusiness(selected)).name} · ${selected.instances.length} 个环境实例 · ${selected.instances.map((i) => i.ns).join('、')}` : ''" wide @close="selected = null">
      <template v-if="selected">
        <div class="application-context"><div><strong>当前操作对象</strong><small>日志、指标、配置和发布使用此环境实例</small></div><OpsSelect v-model="activeInstanceKey" label="应用环境实例" searchable :options="selected.instances.map(i=>({value:instanceKey(i),label:i.ns,description:i.wl.kind+' / '+i.wl.name}))"/><button v-if="auth.can('logs.read')&&auth.can('page.observability')&&selectedInstance" class="btn" @click="inspectLogs(selectedInstance.ns,'')"><OpsIcon name="terminal" :size="14"/>查日志</button><button v-if="auth.can('page.observability')" class="btn" @click="inspectApplication"><OpsIcon name="activity" :size="14"/>看链路</button></div>
        <div class="detail-head"><button v-if="manageable(selected)" class="btn" @click="management=selected"><OpsIcon name="edit" :size="14"/>管理</button>
          <div class="tabs" role="tablist" aria-label="应用详情" style="flex: 1; border: none; padding: 0" @keydown="detailTabKey">
            <button
              v-for="t in detailTabs"
              :id="'app-detail-tab-' + t.id"
              :key="t.id"
              type="button"
              role="tab"
              :aria-selected="detailTab === t.id"
              :tabindex="detailTab === t.id ? 0 : -1"
              aria-controls="app-detail-panel"
              :class="{ active: detailTab === t.id }"
              @click="detailTab = t.id"
            >{{ t.label }}</button>
          </div>
          <button v-if="canReleaseInstance(selectedInstance) && jkOfSelected" class="btn primary" @click="openRelease(selected,selectedInstance)">{{selectedInstance&&canPublishInstance(selectedInstance)?'发布':'回滚'}}</button>
          <span v-else-if="!jkOfSelected" class="text-2" style="font-size: 12px">未关联发布 Job</span>
        </div>

        <div id="app-detail-panel" role="tabpanel" :aria-labelledby="'app-detail-tab-' + detailTab">
        <div v-if="detailTab === 'flow'" class="business-flow">
          <div class="flow-summary"><div><span>环境实例</span><strong>{{selected.instances.length}}</strong></div><div><span>就绪副本</span><strong>{{replicaSummary(selected).ready}}<small>/ {{replicaSummary(selected).total}}</small></strong></div><div><span>当前运行</span><StatusDot :severity="healthOf(selected).sev" :label="healthOf(selected).text" /></div></div>
          <div v-if="creationFailure(selected)" class="inline-note"><span>{{creationFailure(selected)!.namespace}} 的创建任务曾失败。运行状态按当前工作负载展示，创建及业务验证结果请查看任务记录。</span><button v-if="auth.can('page.operations')" class="btn" @click="router.push({path:'/operations',query:{job:creationFailure(selected)!.jobId}})">查看创建任务</button></div><div v-if="configurationFailure(selected)" class="inline-note"><span>{{configurationFailure(selected)!.namespace}} 上次配置更新失败。运行状态按当前工作负载展示，配置变更结果请查看任务记录。</span><button v-if="auth.can('page.operations')" class="btn" @click="router.push({path:'/operations',query:{job:configurationFailure(selected)!.jobId}})">查看配置任务</button></div><h3>业务作业全流程</h3><p class="text-2 flow-description">从构建记录到当前运行，沿业务关联查看执行结果。</p>
          <div class="business-stages"><section><span class="flow-number">01</span><OpsIcon name="branch" /><h4>代码与构建</h4><a v-if="jkOfSelected&&safeWebUrl(jkOfSelected.job.url)" class="btn" :href="safeWebUrl(jkOfSelected.job.url)" target="_blank" rel="noopener noreferrer">打开构建任务<OpsIcon name="external" :size="14" /></a><p class="mono">{{jkOfSelected?.job.name || '未关联 Jenkins 任务'}}</p><StatusDot v-if="releaseBadge(selected,selectedInstance)" :severity="releaseBadge(selected,selectedInstance)!.sev" :label="releaseBadge(selected,selectedInstance)!.text" /><button v-if="canReleaseInstance(selectedInstance)&&jkOfSelected" class="btn" @click="openRelease(selected,selectedInstance)">{{selectedInstance&&canPublishInstance(selectedInstance)?'发起发布':'回滚版本'}}</button></section><section><span class="flow-number">02</span><OpsIcon name="box" /><h4>镜像与运行</h4><button v-if="auth.can('jenkins.read')" class="btn" @click="detailTab='images'">查看镜像版本</button><p class="mono">{{versionOf(selected)}}</p><StatusDot :severity="healthOf(selected).sev" :label="healthOf(selected).text" /><button class="btn" @click="detailTab='run'">查看运行与 Pod</button><button v-if="auth.can('page.observability')" class="btn" @click="inspectApplication()">查看应用链路<OpsIcon name="activity" :size="14"/></button></section><section><span class="flow-number">03</span><OpsIcon name="network" /><h4>业务访问</h4><p>查看命名空间下的访问入口、服务端口和关联配置。</p><button v-if="auth.can('page.entries')" class="btn" @click="scope.setBusiness(groupBusiness(selected));router.push({path:'/entries',query:{ns:selectedInstance?.ns}})">查看资源入口</button><button v-if="auth.can('config.read')" class="btn" @click="configurationSection='nacos';detailTab='config'">配置与 Nacos</button></section></div>
          <div class="inline-note flow-note"><OpsIcon name="circle" :size="17" /><span>构建结果与运行状态分别取自 Jenkins 和 Kubernetes。构建成功后，还需核对当前镜像、Pod 就绪状态和业务访问结果。</span></div>
        </div>
        <div v-else-if="detailTab === 'run'">
          <div v-if="detailLoading" class="inline-note" role="status">正在读取 {{selectedInstance?.ns}} 的运行状态…</div><div v-else-if="detailError" class="inline-note error-note" role="alert">{{detailError}}<button class="btn" @click="loadApplicationDetail()">重试</button></div>
          <div v-for="(i, k) in selected.instances" :key="k" class="env-row" :class="{'selected-environment':selectedInstance&&instanceKey(i)===instanceKey(selectedInstance)}" role="button" tabindex="0" :aria-label="'选择环境实例 '+i.ns" @keydown.enter.prevent="activeInstanceKey=instanceKey(i)" @keydown.space.prevent="activeInstanceKey=instanceKey(i)" @click="activeInstanceKey=instanceKey(i)">
            <span class="badge" style="background: var(--primary-weak)">{{ i.env }}</span>
            <span class="mono">{{ kindsZh[i.wl.kind] }}/{{ i.wl.name }}</span>
            <StatusDot :severity="i.wl.ready === i.wl.desired ? 'ok' : 'warning'" :label="`${i.wl.ready}/${i.wl.desired}`" />
            <span class="mono text-2 img">{{ i.wl.images.join('、') }}</span>
            <span class="go">→</span>
          </div>
          <template v-if="detailData">
            <div class="runtime-heading"><div><h4>运行实例 · {{selectedInstance?.ns}}</h4><span v-if="detailUpdatedAt">更新于 {{detailUpdatedAt}}</span></div><div class="runtime-actions"><WorkloadPowerAction :workload="detailData" @changed="result=>powerChanged(result,detailData!)"/><button class="btn" :disabled="detailRefreshing" @click="loadApplicationDetail({quiet:true})"><OpsIcon name="refresh" :size="13" :class="{'is-spinning':detailRefreshing}"/>{{detailRefreshing?'同步中…':'刷新运行状态'}}</button></div></div>
            <div class="runtime-summary" aria-label="当前实例运行状态"><StatusDot :severity="workloadRuntimeHealth(detailData).sev" :label="workloadRuntimeHealth(detailData).text"/><span>就绪 {{detailData.ready}} / {{detailData.desired}}</span><span>异常 {{detailData.podFailed||0}}</span><span v-if="detailData.podDeleting">删除中 {{detailData.podDeleting}}</span><small>发布结果保留在任务记录，当前状态按实际 Pod 更新。</small></div>
            <div class="table-wrap">
              <table class="data">
                <thead><tr><th>名称</th><th>状态</th><th class="num">就绪</th><th class="num">重启</th><th>节点</th><th class="num">年龄</th><th>操作</th></tr></thead>
                <tbody>
                  <tr v-for="p in detailData.pods" :key="p.uid||p.name">
                    <td class="mono">{{ p.name }}</td>
                    <td><StatusDot :severity="p.severity" :label="p.statusText" /></td>
                    <td class="num">{{ p.ready }}</td>
                    <td class="num">{{ p.restartCount }}</td>
                    <td class="mono text-2">{{ p.node }}</td>
                    <td class="num text-2">{{ fmtAge(p.createdAt) }}</td><td class="pod-actions"><button v-if="auth.can('logs.read')" class="btn" @click="inspectLogs(detailData.namespace,p.name)"><OpsIcon name="terminal" :size="14" />查看日志</button><PodInstanceAction action="restart" :pod="p" :kind="detailData.kind" :name="detailData.name" :workload-uid="detailData.uid||''" :replicas="detailData.desired" :strategy="detailData.strategy" :allowed="detailData.canRestartPods" @changed="result=>podDeleted(result,detailData!)"/><PodInstanceAction action="delete" :pod="p" :kind="detailData.kind" :name="detailData.name" :workload-uid="detailData.uid||''" :allowed="detailData.canDeleteFailedPods" @changed="result=>podDeleted(result,detailData!)"/></td>
                  </tr>
                  <tr v-if="!detailData.pods.length"><td colspan="7" class="runtime-empty">{{detailData.desired>0?'当前没有运行实例，正在等待控制器创建 Pod。':'当前副本数为 0。'}}</td></tr>
                </tbody>
              </table>
            </div>
          </template>
        </div>

        <div v-else-if="detailTab === 'quotas' && selectedInstance"><ApplicationResourcesPanel :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" @updated="loadApplicationDetail({quiet:true});loadApps()"/></div>
        <ApplicationSchedulingPanel v-else-if="detailTab === 'scheduling' && selectedInstance" :key="instanceKey(selectedInstance)"
          :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}"
          :pods="detailData?.pods" @updated="loadApplicationDetail({quiet:true});loadApps()" />
        <ApplicationNodePortsPanel v-else-if="detailTab === 'nodeports' && selectedInstance" :key="instanceKey(selectedInstance)"
          :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" @directory="openNodePortDirectory" />
        <div v-else-if="detailTab === 'environment' && selectedInstance"><ApplicationEnvironmentPanel :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" @updated="loadApplicationDetail({quiet:true});loadApps()"/></div>
        <div v-else-if="detailTab === 'backends' && selectedInstance"><ApplicationBackendInterfaces :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name,uid:selectedInstance.wl.uid,images:selectedInstance.wl.images}"/></div>
        <div v-else-if="detailTab === 'metrics'"><div v-if="detailLoading" class="inline-note" role="status">正在读取当前环境的指标…</div><div v-else-if="detailError" class="inline-note error-note" role="alert"><span>{{detailError}}</span><button class="btn" @click="loadApplicationDetail()">重试</button></div>
          <template v-else>
            <div class="m-grid">
              <div class="m"><span class="text-2">Pod 数</span><b>{{ aggMetrics.count }}</b></div>
              <div class="m"><span class="text-2">CPU（即时）</span><b>{{ fmtCores(aggMetrics.cpu) }}</b></div>
              <div class="m"><span class="text-2">内存（即时）</span><b>{{ fmtBytes(aggMetrics.mem) }}</b></div>
              <div class="m"><span class="text-2">累计重启</span><b>{{ aggMetrics.restarts }}</b></div>
            </div>
            <div class="text-2 m-note">即时快照（metrics-server，15-60s 滞后）。</div>
          </template>
        </div>

        <div v-else-if="detailTab === 'config'">
          <div class="segmented application-config-sections" aria-label="应用配置分类">
            <button :aria-pressed="configurationSection==='files'" @click="configurationSection='files'">配置文件</button>
            <button :aria-pressed="configurationSection==='manifests'" @click="configurationSection='manifests'">运行清单</button>
            <button v-if="auth.can('config.read')" :aria-pressed="configurationSection==='kubernetes'" @click="configurationSection='kubernetes'">Kubernetes 访问</button>
            <button :aria-pressed="configurationSection==='nacos'" @click="configurationSection='nacos'">Nacos 关联</button>
          </div>
          <ApplicationKubernetesAccess v-if="configurationSection==='kubernetes'&&selectedInstance&&auth.can('config.read')"
            :key="instanceKey(selectedInstance)" :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" />
          <ApplicationFilesPanel v-else-if="(configurationSection==='files'||configurationSection==='manifests')&&selectedInstance"
            :key="configurationSection" :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" :view="configurationSection==='files'?'config':'runtime'"/>
          <template v-else-if="configurationSection==='nacos'">
          <ApplicationConfigurationPanel :instances="selectedInstance?[selectedInstance]:[]" @updated="loadApps();loadJenkins()"/>
          <template v-if="catOfSelected">
            <div class="kv"><span class="text-2">负责人</span><b>{{ catOfSelected.owner || '—' }}</b></div>
            <div class="kv"><span class="text-2">多实例</span>
              <span :class="catOfSelected.multiInstance === 'tested' ? 'sev-ok' : 'sev-warning'">
                {{ catOfSelected.multiInstance === 'tested' ? '已验收' : catOfSelected.multiInstance === 'pending' ? '待验证（扩容门禁）' : '单实例约束' }}
              </span>
            </div>
            <div class="kv"><span class="text-2">副本范围</span><b>{{ catOfSelected.minReplicas || '—' }} ~ {{ catOfSelected.maxReplicas || '自动' }}</b></div>
            <div class="kv"><span class="text-2">发布 Job</span><b class="mono">{{ catOfSelected.jenkinsJob || '未关联' }}</b></div>
          </template>
          <div v-else class="text-2" style="padding: 8px 0">该应用未登记服务台账（在「平台设置」维护）。</div>
          <button v-if="auth.can('catalog.write')" class="btn" @click="router.push('/settings')">管理发布任务关联</button><div class="kv"><span class="text-2">业务归属</span><b>{{businessMeta(groupBusiness(selected)).name}}</b></div><h4>镜像</h4>
          <div v-for="(i, k) in selectedInstance?[selectedInstance]:[]" :key="k" class="mono img-line">{{ i.ns }}：{{ i.wl.images.join('、') }}</div>
          </template>
        </div>

        <ApplicationReleaseHistory v-else-if="detailTab === 'changes' && selectedInstance"
          :key="instanceKey(selectedInstance)"
          :target="{namespace:selectedInstance.ns,kind:selectedInstance.wl.kind,name:selectedInstance.wl.name}" />
        <!-- 镜像仓库 -->
        <div v-else-if="detailTab === 'images'">
          <div v-if="harborError" class="inline-note error-note" role="alert"><span>Harbor 连接失败：{{ harborError }}</span><button class="btn" @click="loadHarborStatus().then(() => selected && loadAppImages(selected))">重试</button></div>
          <div v-else-if="!harborOn" class="text-2" style="padding: 10px 0">Harbor 未配置凭据。</div>
          <div v-else-if="appImagesLoading" style="padding: 10px 0"><div class="skeleton" style="width: 40%"></div></div>
          <template v-else>
            <div v-if="!appImages.length" class="text-2" style="padding: 10px 0">当前镜像不属于已配置的 Harbor 地址；完整镜像路径可在「关联配置」查看。</div>
            <div v-for="r in appImages" :key="r.repo" style="margin-bottom: 16px">
              <h4 class="mono">{{ r.repo }}</h4><p class="text-2">当前运行：<code>{{r.current.join(' · ')}}</code></p><div v-if="r.error" class="inline-note error-note">{{r.error}}<button class="btn" @click="loadAppImages(selected)">重试</button></div>
              <div class="table-wrap">
                <table class="data">
                  <thead><tr><th>tag</th><th>推送时间</th></tr></thead>
                  <tbody>
                    <tr v-if="!r.tags.length"><td colspan="2" class="text-2" style="padding: 8px 12px">无 tag</td></tr>
                    <tr v-for="t in r.tags" :key="t.tag">
                      <td class="mono">{{ t.tag }} <span v-if="runningTag(r,t)" class="badge current-image">当前运行</span></td>
                      <td class="text-2">{{ registryTime(t.pushTime) }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
            <div class="text-2" style="font-size: 12px">镜像路径来自当前工作负载。发布时请核对任务的镜像版本格式，有些任务会自动追加环境后缀。</div>
          </template>
        </div>
        </div>
      </template>
    </DetailDrawer>

    <!-- Harbor 镜像浏览（P8） -->
    <DetailDrawer :open="harborOpen" title="Harbor 镜像仓库" :subtitle="harborTagRepo || '项目 → 镜像仓库 → 版本'" wide @close="harborOpen = false">
      <div style="display: flex; gap: 8px; margin-bottom: 10px">
        <OpsSelect v-model="harborRepo" label="Harbor 项目" :options="harborProjects.map(p=>({value:p.name,label:p.name}))" :disabled="harborBusy" @update:model-value="loadHarborRepositories($event)" />
        <button class="btn" :disabled="harborBusy" @click="loadHarborRepositories()">加载</button>
      </div>
      <div v-if="harborError" class="inline-note error-note" role="alert"><span>{{harborError}}</span><button class="btn" :disabled="harborBusy" @click="harborTagRepo?loadTags(harborTagRepo):loadHarborRepositories(harborRepo,{refreshStatus:!harborProjects.length||!harborOn})">重试</button></div><div v-if="harborBusy" style="padding: 10px 0"><div class="skeleton" style="width: 40%"></div></div>
      <template v-else-if="!harborTagRepo">
        <div class="table-wrap">
          <table class="data">
            <thead><tr><th>镜像仓库</th><th class="num">镜像制品</th><th class="num">拉取次数</th><th>更新时间</th></tr></thead>
            <tbody>
              <tr v-if="harborRepos.length === 0"><td colspan="4" class="text-2" style="padding: 10px 12px">无仓库（检查项目名）</td></tr>
              <tr v-for="r in harborRepos" :key="r.name" class="clickable" @click="!harborBusy && loadTags(r.name)">
                <td><button type="button" class="btn mono" :disabled="harborBusy" @click.stop="loadTags(r.name)">{{r.name}}<OpsIcon name="arrow" :size="14" /></button></td>
                <td class="num">{{ r.artifact_count }}</td>
                <td class="num">{{ r.pull_count }}</td>
                <td class="text-2">{{ registryTime(r.update_time) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
      <template v-else>
        <div style="display: flex; align-items: center; gap: 10px; margin-bottom: 8px">
          <button class="btn" :disabled="harborBusy" @click="harborTagRepo = ''; harborError = ''">← 返回仓库列表</button>
          <b class="mono">{{ harborTagRepo }}</b>
        </div>
        <div class="table-wrap">
          <table class="data">
            <thead><tr><th>tag</th><th>推送时间</th><th>最近拉取</th></tr></thead>
            <tbody>
              <tr v-if="harborTags.length === 0"><td colspan="3" class="text-2" style="padding: 10px 12px">无 tag</td></tr>
              <tr v-for="t in harborTags" :key="t.tag">
                <td class="mono">{{ t.tag }}</td>
                <td class="text-2">{{ registryTime(t.pushTime) }}</td>
                <td class="text-2">{{ registryTime(t.pullTime) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </DetailDrawer>

    <DetailDrawer :open="releaseOpen" :title="releaseReview?'核对发布方案':'发起发布'" :subtitle="releaseApp+' · '+releaseNamespace" @close="!submitting && (releaseOpen=false)">
      <template v-if="releaseJob"><div v-if="!releaseReview&&!releasing" class="segmented" aria-label="发布方式" style="margin-bottom:24px"><button aria-pressed="true">发布新版本</button><button v-if="releaseInstance&&canPublishInstance(releaseInstance,'jenkins.rollback')" @click="releaseOpen=false;rollbackOpen=true">回滚版本</button></div><div class="inline-note jenkins-job"><OpsIcon name="branch" /><div><strong>Jenkins / {{releaseJob.name}}</strong>{{releaseSource}} · 参数来自当前任务定义<small v-if="releaseBranchSource" style="display:block;margin-top:7px">沿用上次发布分支 · {{releaseBranchSource}}</small></div></div>
        <div v-if="releaseTargets.length>1" class="inline-note suite-note"><OpsIcon name="alert" :size="18" /><div><strong>这是共享流水线，关联 {{releaseTargets.length}} 个工作负载</strong><p>{{releaseTargets.map(e=>e.namespace+'/'+e.name).join('、')}}</p><small>本次操作按流水线参数执行，可能同时更新整个套件。</small></div></div><div v-if="currentRelease" class="rel-status" :class="releasePhase?.phase"><StatusDot :severity="releasePhase?.phase==='success'?'ok':releasePhase?.phase==='failure'?'danger':releasing?'warning':'unknown'" :label="releaseLabel(releasePhase?.phase||'unknown',!!currentRelease?.mode)" /><span v-if="releasePhase?.number"> · #{{releasePhase.number}}</span><p v-if="releasePhase?.detail">{{releasePhase.detail}}</p><p v-if="currentRelease.error">{{currentRelease.error}}</p><p v-if="releasing">关闭抽屉后继续跟踪，可在「变更任务」查看。</p></div>
        <ReleaseControls v-if="currentRelease" :record="currentRelease" republish @republish="prepareRepublish"/>
        <div v-if="releaseLoading" class="loading-block"><div v-for="n in 3" :key="n" class="skeleton"></div></div>
        <template v-else-if="!releasing">
          <template v-if="releaseReview"><dl class="key-values"><dt>业务应用</dt><dd>{{releaseApp}}</dd><dt>目标环境</dt><dd>{{releaseNamespace}}</dd><dt>变更原因</dt><dd>{{releaseReason}}</dd></dl><h3 class="review-title">将提交的 Jenkins 参数</h3><div class="param-review"><div v-for="(value,name) in reviewParams" :key="name"><code>{{name}}</code><span>{{releaseParams.find(p=>p.name===name)?.type.includes('Password')?'••••••••':value||'（空）'}}</span></div><p v-if="!releaseParams.length" class="text-2">该任务不需要构建参数。</p></div><label class="check-row"><input v-model="releaseConfirmed" type="checkbox" />我已核对目标环境和参数，确认触发真实构建与发布。</label></template>
          <template v-else><div v-if="!releaseParams.length&&!releaseError" class="inline-note">该 Jenkins 任务没有参数定义。</div><label v-for="p in visibleReleaseParams" :key="p.name" class="form-field"><span>{{paramLabels[p.name]||p.name}}<code v-if="paramLabels[p.name]">{{p.name}}</code></span><OpsSelect v-if="p.choices?.length" v-model="releaseValues[p.name]" :label="paramLabels[p.name]||p.name" :options="p.choices.map(c=>({value:c,label:p.name==='mode'?(c==='deploy'?'发布 · deploy':c==='rollback'?'回滚 · rollback':c):p.name==='ACTION'?(sourceActions[c]||c):c}))" /><OpsSelect v-else-if="p.type.includes('Boolean')" v-model="releaseValues[p.name]" :label="p.name" :options="[{value:'true',label:'是'},{value:'false',label:'否'}]" /><textarea v-else-if="p.type.includes('Text')" v-model="releaseValues[p.name]" class="field mono" rows="4" :aria-label="p.name"></textarea><input v-else v-model="releaseValues[p.name]" :type="p.type.includes('Password')?'password':'text'" class="field mono" :placeholder="p.defaultValue||'请输入 '+(paramLabels[p.name]||p.name)" :disabled="rollbackMode&&p.name==='BRANCH'" :aria-label="paramLabels[p.name]||p.name" autocomplete="off" /><small>{{rollbackMode&&p.name==='BRANCH'?'回滚由 Jenkins 使用上一版本，不提交 BRANCH。':p.description}}</small></label><label class="form-field"><span>变更原因</span><textarea ref="releaseReasonInput" v-model="releaseReason" aria-label="变更原因" class="field" rows="3" maxlength="300" placeholder="说明本次发布解决的问题" /><small>随任务参数记录到操作审计。</small></label></template>
        </template><p v-if="releaseError" class="form-error" role="alert">{{releaseError}}</p><button v-if="releaseError&&!releaseParams.length&&!releaseLoading" class="btn" @click="openRelease(releaseApp,releaseInstance||undefined)">重新获取参数</button>
      </template><template #footer><button class="btn" :disabled="submitting" @click="releaseReview?(releaseReview=false):(releaseOpen=false)">{{releaseReview?'修改方案':'关闭'}}</button><button v-if="releasing" class="btn primary" @click="router.push('/operations')">查看变更任务<OpsIcon name="arrow" :size="15" /></button><button v-else class="btn primary" :disabled="submitting||releaseLoading||!releaseJob||!releaseReady" @click="releaseReview?submitRelease():reviewRelease()">{{releaseReview?'确认发布':'核对方案'}}</button></template>
    </DetailDrawer>
    <RollbackDrawer v-if="rollbackOpen" :open="rollbackOpen" :job="releaseJob?.name||''" :app="releaseApp" @close="rollbackOpen=false" @publish="rollbackOpen=false;releaseOpen=true" />
  </div>
</template>

<style scoped>
.runtime-actions{display:flex;gap:8px;align-items:center;flex-wrap:wrap}

.runtime-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;margin:24px 0 14px}.runtime-heading>div{display:flex;align-items:baseline;gap:12px;flex-wrap:wrap}.runtime-heading h4{margin:0}.runtime-heading>div>span{font-size:10px;color:var(--text-2)}.runtime-heading .btn{font-size:11px;white-space:nowrap}.runtime-summary{display:flex;align-items:center;gap:17px;flex-wrap:wrap;padding:13px 0 17px;font-size:12px;color:var(--text-2)}.runtime-summary small{font-size:10px;flex-basis:100%}.pod-actions{min-width:220px}.pod-actions .btn{margin:3px 6px 3px 0;font-size:11px}.runtime-empty{padding:28px!important;text-align:center;color:var(--text-2);font-size:12px}

.application-ownership{display:flex;align-items:center;gap:9px;flex-wrap:wrap;margin:8px 0 0 40px;font-size:11px;color:var(--text-2)}.group-edit{display:inline-flex;align-items:center;gap:4px;border:1px solid var(--control-border);border-radius:5px;background:var(--panel);color:var(--text-1);padding:3px 6px;font-size:10px;cursor:pointer}.group-edit:hover{border-color:var(--text-2);background:var(--bg)}.group-edit:focus-visible{outline:2px solid var(--primary);outline-offset:2px}
.application-context{display:flex;align-items:center;gap:12px;flex-wrap:wrap;padding:15px 16px;background:var(--info-weak);border:1px solid var(--info-border);border-radius:10px;margin-bottom:19px}.application-context>div{margin-right:auto}.application-context strong,.application-context small{display:block}.application-context strong{font-size:12px}.application-context small{font-size:11px;color:var(--text-2);margin-top:5px}.application-context .ops-select{min-width:190px}.env-row.selected-environment{background:var(--info-weak);border-left:3px solid var(--focus-border)}@media(max-width:700px){.application-context>div{flex:1 0 100%}.application-context .ops-select{flex:1 0 100%;width:100%}}

.app-name .resource-id{font-family:var(--mono);font-size:11px;overflow-wrap:anywhere}
.app-actions{white-space:normal}.app-actions .btn{margin:3px 3px 3px 0}.detail-head{flex-wrap:wrap}

.history-note{display:flex;align-items:center;gap:3px;margin-top:7px;padding:0;border:0;background:none;color:var(--text-2);font-size:11px;text-align:left}.history-link{display:inline-flex;align-items:center;gap:2px;border:0;padding:0;background:none;color:var(--text-1);font:inherit;text-decoration:underline}.history-note:hover{color:var(--text-1);text-decoration:underline}

.creation-status{padding:24px;margin-bottom:18px}.creation-status-heading{display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap}.creation-status h3{font-size:16px;margin:0}.creation-status p{font-size:13px;line-height:1.8}.creation-status .kv{padding:12px 0;border-top:1px solid var(--border);align-items:flex-start}.creation-status .kv>span:first-child{flex:0 0 90px}.creation-status .kv>code,.creation-status .kv>span:last-child{min-width:0;overflow-wrap:anywhere}.creation-status-actions{display:flex;gap:10px;flex-wrap:wrap;margin:20px 0 8px}@media(max-width:600px){.creation-status{padding:18px}.creation-status .kv{flex-direction:column;gap:6px}.creation-status .kv>span:first-child{flex-basis:auto}}
.suite-note{margin:16px 0;background:var(--warn-weak);color:var(--warn)}.suite-note p{overflow-wrap:anywhere;font-size:12px;line-height:1.8}.integration-strip{display:grid;grid-template-columns:1fr 1fr;gap:14px;margin-bottom:24px}.integration-strip>div{display:flex;align-items:center;gap:12px;border:1px solid var(--border);background:var(--panel);border-radius:12px;padding:17px}.integration-strip span{flex:1;min-width:0}.integration-strip strong{font-size:14px}.integration-strip small{display:block;margin-top:5px;font-size:12px;color:var(--text-2)}.current-image{color:var(--ok);background:var(--ok-weak);margin-left:8px}.integration-strip .btn{white-space:nowrap}@media(max-width:1050px){.integration-strip{grid-template-columns:1fr}}
.detail-head { display: flex; align-items: center; gap: 12px; margin-bottom: 8px; }
.env-row { display: flex; align-items: center; gap: 10px; padding: 10px 4px; border-bottom: 1px solid var(--border); cursor: pointer; font-size: 13px; }
.env-row:hover { color: var(--primary); }
.img { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.go { color: var(--text-2); }
h4 { margin: 16px 0 8px; font-size: 14px; }
.m-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; margin: 12px 0; }
.m { display: flex; flex-direction: column; gap: 4px; background: var(--bg); border-radius: 6px; padding: 12px; }
.m b { font-size: 20px; }
.m-note { font-size: 12px; margin-top: 10px; }
.kv { display: flex; gap: 10px; align-items: baseline; padding: 6px 0; font-size: 13px; }
.img-line { font-size: 12px; padding: 4px 0; word-break: break-all; }
.rel-status { border-radius: 8px; padding: 12px 14px; margin-bottom: 14px; font-size: 14px; font-weight: 500; }
.rel-status.queued { background: var(--unknown-weak); color: var(--text-1); }
.rel-status.building { background: var(--warn-weak); color: var(--warn); }
.rel-status.success { background: var(--ok-weak); color: var(--ok); }
.rel-status.failure { background: var(--danger-weak); color: var(--danger); }
.rel-status.aborted { background: var(--unknown-weak); color: var(--text-2); }

.app-table{margin-bottom:26px}.app-table table{min-width:900px}.app-name{display:flex;align-items:center;gap:11px;border:0;background:transparent;padding:0;text-align:left;font-size:14px;font-weight:600;color:var(--text-1);max-width:270px}.app-name>span:last-child{overflow-wrap:anywhere}.app-name small{display:block;font-size:11px;color:var(--text-2);font-weight:400;margin-top:6px}.app-symbol{border:1px solid var(--border);width:29px;height:29px;border-radius:8px;display:grid;place-items:center;color:var(--text-2);flex-shrink:0}.app-name:hover{color:var(--info)}.image-cell{max-width:250px}.image-cell>span{display:block;font-size:12px;color:var(--text-2);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.app-actions{white-space:normal;min-width:170px}.app-actions .btn+.btn{margin-left:0}.inline-note.error-note{margin-bottom:20px}.detail-head{flex-wrap:wrap;margin-bottom:25px}.business-flow h3{font-size:17px;margin:26px 0 7px}.flow-description{font-size:13px;margin:0 0 22px}.flow-summary{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));padding:5px 0 24px;border-bottom:1px solid var(--border)}.flow-summary>div{border-left:1px solid var(--border);padding-left:22px}.flow-summary>div:first-child{padding-left:0;border:0}.flow-summary>div>span:first-child{font-size:12px;color:var(--text-2);display:block;margin-bottom:13px}.flow-summary strong{font-size:27px;font-weight:550}.flow-summary small{font-size:13px;font-weight:400;color:var(--text-2);margin-left:5px}.business-stages{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:13px}.business-stages section{border:1px solid var(--border);border-radius:10px;padding:19px 17px;display:flex;flex-direction:column;gap:11px;position:relative;min-width:0}.business-stages h4{margin:0;font-size:14px}.business-stages p{font-size:12px;color:var(--text-2);margin:0 0 4px;line-height:1.8;overflow-wrap:anywhere;flex:1}.business-stages .btn{font-size:12px}.flow-number{position:absolute;right:15px;top:17px;color:var(--text-3);font-size:12px}.flow-note{margin-top:23px}.jenkins-job{margin-bottom:24px}.rel-status p{font-size:12px;font-weight:400;line-height:1.7}.form-field{font-size:13px}.review-title{font-size:15px;margin:28px 0 14px}.param-review{border:1px solid var(--border);border-radius:10px;overflow:hidden}.param-review>div{display:grid;grid-template-columns:130px minmax(0,1fr);gap:15px;padding:13px 15px;border-top:1px solid var(--border);font-size:13px}.param-review>div:first-child{border:0}.param-review code{font-size:11px;color:var(--text-2)}.param-review span{overflow-wrap:anywhere}.param-review p{padding:0 15px;font-size:13px}
@media(max-width:700px){.business-stages{grid-template-columns:1fr}.flow-summary>div{padding-left:13px}.flow-summary strong{font-size:24px}.param-review>div{grid-template-columns:100px minmax(0,1fr)}}
.application-config-sections{display:inline-flex;flex-wrap:wrap;margin-bottom:22px;max-width:100%}
</style>
