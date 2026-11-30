<script setup lang="ts">
import type {DeploymentEndpoint} from '../../api/appdeploy'
import {safeWebUrl} from '../../utils/resourceEntries'
import {toast} from '../../utils/toast'
import {copyText} from '../../utils/clipboard'
import OpsIcon from './OpsIcon.vue'
defineProps<{endpoints:DeploymentEndpoint[];ready?:boolean}>()
const labels={internal:'集群内访问',nodeport:'NodePort',ingress:'Ingress 域名'}
async function copy(value:string){
 try{
  await copyText(value)
  toast('访问地址已复制','ok')
 }catch{toast('请选中地址手动复制','error')}
}
</script>
<template>
 <section v-if="endpoints.length" class="application-endpoints" aria-label="应用访问地址">
  <div class="access-heading"><h3>{{ready?'应用访问地址':'访问方案'}}</h3><span>{{ready?'来自实际创建的集群资源':'部署后确认实际地址'}}</span></div>
  <article v-for="e in endpoints" :key="e.kind+e.address" class="access-row">
   <span class="access-emblem"><OpsIcon :name="e.kind==='internal'?'layers':'globe'" :size="18"/></span>
   <div class="access-detail"><strong>{{labels[e.kind]}}</strong><code>{{e.address}}</code><p>{{e.note}}</p></div>
   <div class="access-actions"><span v-if="e.pending" class="pending-port">自动分配</span><button v-else class="btn" :aria-label="'复制'+labels[e.kind]+'地址'" @click="copy(e.address)">复制</button><a v-if="ready&&!e.pending&&e.kind!=='internal'&&safeWebUrl(e.address)" class="btn" :href="safeWebUrl(e.address)" target="_blank" rel="noopener noreferrer">访问<OpsIcon name="external" :size="14"/></a></div>
  </article>
 </section>
</template>
<style scoped>
.application-endpoints{margin:24px 0;border:1px solid var(--border);border-radius:12px;background:var(--panel);overflow:hidden}.access-heading{display:flex;justify-content:space-between;gap:12px;align-items:center;padding:16px 18px;border-bottom:1px solid var(--border)}.access-heading h3{font-size:14px;margin:0}.access-heading>span{font-size:11px;color:var(--text-2)}.access-row{display:flex;align-items:flex-start;gap:12px;padding:18px}.access-row+.access-row{border-top:1px solid var(--border)}.access-emblem{width:32px;height:32px;flex-shrink:0;display:grid;place-items:center;border:1px solid var(--border);border-radius:8px;color:var(--text-2);background:var(--bg)}.access-detail{flex:1;min-width:0}.access-detail strong{font-size:12px;font-weight:600}.access-detail code{display:block;font:12px/1.8 ui-monospace,SFMono-Regular,monospace;color:var(--text-1);overflow-wrap:anywhere;user-select:all;margin-top:5px}.access-detail p{font-size:11px;line-height:1.8;color:var(--text-2);margin:5px 0 0}.access-actions{display:flex;gap:7px;flex-shrink:0}.access-actions .btn{min-height:32px;font-size:11px;padding:5px 10px}.pending-port{font-size:11px;color:var(--text-2);padding-top:5px}@media(max-width:600px){.access-heading{align-items:flex-start;flex-direction:column;gap:5px}.access-row{gap:10px;padding:15px;flex-wrap:wrap}.access-detail{flex-basis:calc(100% - 45px)}.access-actions{margin-left:42px}}
</style>
