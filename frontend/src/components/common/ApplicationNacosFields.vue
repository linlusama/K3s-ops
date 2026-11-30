<script setup lang="ts">
import {computed,watch} from 'vue'
import {defaultNacosBinding,nacosConfigDraft,type NacosBinding,type DeploymentNacosProfile} from '../../api/appdeploy'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
import {useAuthStore} from '../../stores/auth'
const auth=useAuthStore()
const props=defineProps<{profiles:DeploymentNacosProfile[];business:string;namespace:string;name:string}>()
const model=defineModel<NacosBinding|undefined>()
const emit=defineEmits<{toggle:[enabled:boolean]}>()
const choices=computed(()=>props.profiles.filter(p=>p.business===props.business&&p.namespace===props.namespace))
const profile=computed(()=>choices.value.find(p=>p.id===model.value?.profile))
function toggle(enabled:boolean){
 const p=choices.value[0]
 if(!p)return
 model.value=enabled?defaultNacosBinding(p,props.name):undefined
 emit('toggle',enabled)
}
watch([()=>props.business,()=>props.namespace],()=>{if(model.value&&!choices.value.some(p=>p.id===model.value?.profile))model.value=undefined},{immediate:true})
watch(()=>props.name,(name,old)=>{if(model.value&&(!model.value.serviceName||model.value.serviceName===old))model.value.serviceName=name})
watch(()=>model.value?.config,enabled=>{if(!model.value)return;if(!enabled)model.value.configs=[];else if(!model.value.configs.length)model.value.configs=[nacosConfigDraft(profile.value)]})
function switchProfile(id:string){if(model.value){model.value.profile=id;model.value.configs=model.value.config?[nacosConfigDraft(profile.value)]:[]}}
</script>
<template>
 <section class="nacos-section" aria-label="Nacos 接入">
  <label class="nacos-toggle"><span class="nacos-icon"><OpsIcon name="network" :size="20"/></span><span><strong>配置中心与注册中心</strong><small>Nacos · 随环境绑定，发布后核对服务注册</small></span><input type="checkbox" aria-label="接入 Nacos" :checked="!!model" :disabled="!choices.length" @change="toggle(($event.target as HTMLInputElement).checked)"></label>
  <p v-if="!choices.length" class="note">当前业务与命名空间尚未配置 Nacos 连接。</p>
  <template v-if="model&&profile">
   <div class="connection"><div><span>连接实例</span><strong>{{profile.namespace==='dev'?'开发环境':'测试环境'}} · Nacos 2.5.3</strong></div><div><span>Nacos 命名空间</span><code>{{profile.tenant}}</code></div><div><span>默认配置分组</span><code>{{nacosConfigDraft(profile).group}}</code></div><div><span>服务发现分组</span><code>{{profile.discoveryGroup||profile.group}}</code></div><div v-if="profile.metadataType"><span>应用元数据模式</span><code>{{profile.metadataType}}</code></div><p>{{profile.serverAddr}}</p></div>
   <OpsSelect v-if="choices.length>1" :model-value="model.profile" :options="choices.map(p=>({value:p.id,label:p.id}))" label="Nacos 连接" @update:model-value="switchProfile"/>
   <div class="services"><label><input v-model="model.config" type="checkbox">配置中心<small>读取业务与公共配置</small></label><label><input v-model="model.discovery" type="checkbox">注册中心<small>自动注册与服务发现</small></label></div>
   <div class="fields"><label><span>服务名称</span><input v-model.trim="model.serviceName" class="field mono" aria-label="Nacos 服务名称" :placeholder="name"><small>作为 Spring 应用名与注册服务名。</small></label><div><span>客户端接入方式</span><OpsSelect v-model="model.mode" label="Nacos 客户端模式" :options="[{value:'spring-import',label:'Spring Config Import',description:'Spring Boot 2.4+ / 新版 Spring Cloud Alibaba'},{value:'spring-bootstrap',label:'Spring Bootstrap',description:'已启用 bootstrap 的兼容项目'}]"/></div></div>
   <div v-if="model.config" class="configs"><label class="fallback-type"><span>无后缀 Data ID 的格式</span><OpsSelect v-model="model.fileExtension" label="无后缀配置格式" :options="[{value:'yaml',label:'YAML'},{value:'properties',label:'Properties'}]"/><small>例如 common；带 .yaml / .yml / .properties 后缀的配置按文件名识别。</small></label><div class="config-heading"><strong>应用要读取的配置</strong><button type="button" class="btn" :disabled="model.configs.length>=20" @click="model.configs.push(nacosConfigDraft(profile))"><OpsIcon name="plus" :size="14"/>添加配置</button></div><div v-for="(c,i) in model.configs" :key="i" class="config-row"><label><span>Data ID</span><input v-model.trim="c.dataId" class="field mono" :aria-label="'Nacos Data ID '+(i+1)" placeholder="例如 shop-app-fortis.yml"></label><label><span>配置分组</span><OpsSelect v-model="c.group" :label="'Nacos 配置分组 '+(i+1)" :options="profile.configGroups.map(g=>({value:g,label:g,description:g===profile?.group?'业务专属配置':'公共共享配置 · 只读'}))"/></label><button type="button" class="btn icon-btn" :aria-label="'移除 Nacos 配置 '+(i+1)" @click="model.configs.splice(i,1)"><OpsIcon name="close" :size="14"/></button></div><p class="note">填写已存在的 Data ID，预览时校验应用账号、配置读取和 Dubbo 启动探测权限。新配置可先到「配置中心 · 业务配置」创建。</p><router-link v-if="auth.can('nacos.write')&&auth.can('page.nacos')" class="btn create-config" target="_blank" :to="{path:'/config',query:{tab:'nacos',instance:profile.instance,tenant:profile.tenant,group:profile.group,create:'1'}}">在新窗口创建配置<OpsIcon name="external" :size="13"/></router-link></div>
   <p class="auth-note"><OpsIcon name="shield" :size="16"/>Spring 与 Dubbo 连接统一使用当前业务的 Secret 凭据，发布前自动核对权限。</p>
   <p class="note">配置按业务分组隔离，服务发现分组由环境连接单独管理。跨业务调用还需匹配应用的 RPC 接口分组与版本。应用元数据沿用 local 自省模式，避免 remote 模式的动态 Group 越过配置隔离边界。</p>
   <p class="note">应用需要引入匹配版本的 Spring Cloud Alibaba Nacos 客户端。注册中心启用后，平台会核对每个就绪 Pod 的 IP、端口与健康状态。</p>
  </template>
 </section>
</template>
<style scoped>
.nacos-section{margin-top:28px;padding:20px;border:1px solid var(--border);border-radius:12px;background:var(--panel)}.nacos-toggle{display:flex;align-items:center;gap:12px;cursor:pointer}.nacos-toggle>span:nth-child(2){flex:1}.nacos-toggle strong{display:block;font-size:14px}.nacos-toggle small{display:block;margin-top:4px;color:var(--text-2);font-size:12px}.nacos-icon{width:38px;height:38px;display:grid;place-items:center;border-radius:10px;background:var(--bg)}input[type=checkbox]{width:17px;height:17px;accent-color:var(--text-1)}.connection{display:grid;grid-template-columns:1.3fr 1fr 1fr;gap:16px;background:var(--bg);border-radius:9px;padding:16px;margin-top:20px}.connection span,.fields>div>span,.fields label>span,.config-row label>span{display:block;color:var(--text-2);font-size:12px;margin-bottom:8px}.connection strong,.connection code{font-size:12px;overflow-wrap:anywhere}.connection p{grid-column:1/-1;margin:0;font-size:12px;color:var(--text-2);overflow-wrap:anywhere}.services{display:flex;gap:28px;margin:22px 0}.services label{display:flex;align-items:center;gap:8px;font-size:13px;flex-wrap:wrap}.services small{display:block;width:100%;padding-left:25px;font-size:11px;color:var(--text-2)}.fields{display:grid;grid-template-columns:1fr 1fr;gap:18px}.fields .field,.config-row .field{width:100%;box-sizing:border-box}.fields small{display:block;font-size:11px;color:var(--text-2);margin-top:7px}.fields .ops-select,.config-row .ops-select{width:100%}.configs{margin-top:24px}.fallback-type{display:grid;gap:8px;font-size:12px;margin-bottom:22px}.fallback-type small{color:var(--text-2);font-size:11px}.config-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;font-size:13px;margin-bottom:14px}.config-row{display:grid;grid-template-columns:1.2fr 1fr 34px;gap:12px;margin:14px 0;align-items:end;min-width:0}.config-row label{min-width:0}.note,.auth-note{font-size:12px;line-height:1.7;color:var(--text-2);margin:14px 0 0}.auth-note{display:flex;gap:8px;align-items:center;padding-top:18px;border-top:1px solid var(--border);margin-top:22px}@media(max-width:700px){.nacos-section{padding:16px}.connection{grid-template-columns:1fr 1fr}.connection>div:first-child{grid-column:1/-1}.fields{grid-template-columns:1fr}.services{gap:16px}.config-row{grid-template-columns:1fr 34px}.config-row label:nth-child(2){grid-column:1;grid-row:2}.config-row>button{grid-column:2;grid-row:1/3}.auth-note{align-items:flex-start}}
</style>
