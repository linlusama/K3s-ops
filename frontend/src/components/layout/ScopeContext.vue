<script setup lang="ts">
import {computed} from 'vue'
import {useRoute} from 'vue-router'
import {useScopeStore} from '../../stores/scope'
import {useAuthStore} from '../../stores/auth'
import {businessMeta} from '../../utils/business'
import {contextMode} from '../../utils/workspaceUX'
import OpsIcon from '../common/OpsIcon.vue'
const scope=useScopeStore(),route=useRoute(),auth=useAuthStore()
const mode=computed(()=>contextMode(route.path))
const usesEnvironment=computed(()=>['environment','business-environment'].includes(mode.value))
const usesBusiness=computed(()=>['business','business-environment'].includes(mode.value))
const active=computed(()=>(usesEnvironment.value&&!!scope.envId)||(usesBusiness.value&&!!scope.businessId))
function clear(){if(usesEnvironment.value)scope.set('');if(usesBusiness.value)scope.setBusiness('')}
</script>
<template>
 <div class="scope-context" :class="{filtered:active}" aria-label="当前页面范围">
  <span class="context-label"><OpsIcon :name="mode==='cluster'?'server':mode==='personal'?'shield':'filter'" :size="13"/>{{mode==='cluster'?'集群视图':mode==='personal'?'个人范围':'当前范围'}}</span>
  <template v-if="mode==='cluster'"><span>当前集群 · {{route.path==='/nodes'?'所有节点':route.path==='/environments'?'环境登记':route.path==='/namespaces'?'Kubernetes 命名空间':route.path==='/access'?'账号与权限':route.path==='/search'?'所有可访问命名空间':'资源'}}</span></template>
  <template v-else-if="mode==='personal'"><span>个人接入 · 按账号权限生效</span></template>
  <template v-else>
   <button v-if="usesEnvironment&&scope.envId" class="scope-chip" aria-label="清除环境筛选" @click="scope.set('')">{{scope.envId.startsWith('namespace:')?'命名空间':'环境'}}：{{scope.envId.replace(/^namespace:/,'')}}<OpsIcon name="close" :size="11"/></button><span v-else-if="usesEnvironment">{{auth.restricted?'授权环境':'全部环境'}}</span>
   <button v-if="usesBusiness&&scope.businessId" class="scope-chip" aria-label="清除业务筛选" @click="scope.setBusiness('')">业务：{{businessMeta(scope.businessId).name}}<OpsIcon name="close" :size="11"/></button><span v-else-if="usesBusiness">{{auth.restricted?'授权业务':'全部业务'}}</span>
   <span v-else-if="scope.businessId" class="scope-inactive">当前页面不按业务过滤</span>
   <button v-if="active" class="clear-scope" @click="clear">清除范围筛选</button>
  </template>
 </div>
</template>
<style scoped>
.scope-context{display:flex;align-items:center;gap:12px;flex-wrap:wrap;min-height:39px;padding:8px 30px;border-bottom:1px solid var(--border);background:var(--panel);font-size:11px;color:var(--text-2)}.scope-context.filtered{background:var(--info-weak)}.context-label{display:flex;align-items:center;gap:6px;font-weight:600;color:var(--text-2);white-space:nowrap}.scope-chip{display:flex;align-items:center;gap:8px;max-width:100%;border:1px solid var(--info-border);background:var(--panel);color:var(--info);font:inherit;border-radius:5px;padding:3px 7px;cursor:pointer;overflow-wrap:anywhere}.scope-chip:hover{border-color:var(--control-hover)}.clear-scope{margin-left:auto;border:0;background:none;color:var(--info);font:inherit;cursor:pointer;padding:3px 0}.clear-scope:hover{text-decoration:underline}.scope-inactive{color:var(--text-3)}@media(max-width:700px){.scope-context{padding:8px 17px;gap:8px}.scope-context>span:not(.context-label){line-height:1.6}.clear-scope{margin-left:0}}
</style>
