<script setup lang="ts">
import {computed,watch,nextTick} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {useAuthStore} from '../stores/auth'
import {allowedConfigurationSections,configurationSection} from '../utils/configurationCenter'
import NacosConfigurationPanel from '../components/configuration/NacosConfigurationPanel.vue'
import ClusterConfigurationPanel from '../components/configuration/ClusterConfigurationPanel.vue'

const route=useRoute(),router=useRouter(),auth=useAuthStore()
const sections=computed(()=>allowedConfigurationSections(auth.permissions))
const selected=computed(()=>configurationSection(route.query.tab,auth.permissions))
const active=computed(()=>sections.value.find(s=>s.id===selected.value))
async function select(tab:string){await router.replace({path:'/config',query:{...route.query,tab,create:undefined}});await nextTick();document.getElementById('config-tab-'+tab)?.focus()}
watch(()=>[route.query.tab,auth.accessKey],()=>{
 if(selected.value&&route.query.tab!==selected.value)void router.replace({path:'/config',query:{...route.query,tab:selected.value}})
},{immediate:true})
</script>

<template>
 <div class="page-container configuration-center">
  <div class="page-heading"><div><h1>配置中心</h1><p>在同一处管理业务配置、集群参数与凭据。</p></div></div>
  <div class="configuration-tabs" role="tablist" aria-label="配置类型">
   <button v-for="section in sections" :id="`config-tab-${section.id}`" :key="section.id" role="tab" :aria-selected="selected===section.id" :aria-controls="`config-panel-${section.id}`" :tabindex="selected===section.id?0:-1" @click="select(section.id)" @keydown.right.prevent="select(sections[(sections.indexOf(section)+1)%sections.length]!.id)" @keydown.left.prevent="select(sections[(sections.indexOf(section)+sections.length-1)%sections.length]!.id)"><strong>{{section.label}}</strong><span>{{section.type}}</span></button>
  </div>
  <section v-if="active" :id="`config-panel-${selected}`" role="tabpanel" :aria-labelledby="`config-tab-${selected}`" class="configuration-content">
   <div class="section-intro"><span>{{active.description}}</span><small v-if="selected==='nacos'">Nacos 配置空间与 Kubernetes 命名空间分别管理</small></div>
   <NacosConfigurationPanel v-if="selected==='nacos'"/>
   <ClusterConfigurationPanel v-else :key="selected" :kind="selected==='secret'?'secret':'configmap'"/>
  </section>
 </div>
</template>

<style scoped>
.configuration-tabs{display:flex;gap:28px;border-bottom:1px solid var(--border);margin-bottom:22px;overflow-x:auto}.configuration-tabs button{display:flex;gap:8px;align-items:center;white-space:nowrap;position:relative;background:none;border:0;padding:0 2px 15px;color:var(--text-2);font-size:14px;transition:color 150ms}.configuration-tabs button strong{font-weight:500}.configuration-tabs button span{font-size:11px;border-radius:5px;background:var(--side);padding:3px 6px}.configuration-tabs button[aria-selected=true]{color:var(--text-1)}.configuration-tabs button[aria-selected=true] strong{font-weight:650}.configuration-tabs button[aria-selected=true]::after{content:'';position:absolute;bottom:0;left:0;right:0;height:2px;background:var(--text-1);border-radius:2px}.section-intro{display:flex;justify-content:space-between;gap:12px;color:var(--text-2);font-size:13px;line-height:1.7;margin-bottom:18px;flex-wrap:wrap}.section-intro small{font-size:11px}.configuration-content{min-width:0}@media(max-width:700px){.configuration-tabs{gap:20px}.configuration-tabs button{gap:5px;font-size:13px}}
</style>
