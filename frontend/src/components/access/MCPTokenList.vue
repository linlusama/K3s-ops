<script setup lang="ts">
import {ref} from 'vue'
import {applicationScopeText} from '../../utils/accessRoles'
import {type MCPToken,mcpTokenState,mcpActionNames} from '../../api/mcp'
defineProps<{tokens:MCPToken[];busy?:boolean;canRevoke?:boolean}>()
const emit=defineEmits<{revoke:[id:string]}>(),confirm=ref('')
function date(v?:string){return v?new Date(v).toLocaleString('zh-CN',{hour12:false}):'尚未使用'}
</script>
<template>
 <div class="token-list">
  <p v-if="!tokens.length" class="empty">还没有个人 Token。</p>
  <article v-for="t in tokens" :key="t.id"><div class="heading"><div><strong>{{t.name}}</strong><small>{{t.id}}</small></div><span :class="{valid:mcpTokenState(t)==='有效'}">{{mcpTokenState(t)}}</span></div>
   <p v-if="t.purpose">{{t.purpose}}</p>
   <div v-if="t.inheritWebPermissions" class="actions"><span>跟随网页权限</span></div>
   <template v-else>
    <p>{{t.limits.scope.allBusinesses?'全部业务':t.limits.scope.businesses.join('、')}} · {{t.limits.scope.allNamespaces?'全部命名空间':t.limits.scope.namespaces.join('、')}} · {{applicationScopeText(t.limits.scope)}}</p>
    <div class="actions"><span v-for="a in t.actions" :key="a">{{mcpActionNames[a]||a}}</span></div>
   </template>
   <div class="foot"><small>到期 {{date(t.expiresAt)}}<br>最近使用 {{date(t.lastUsedAt)}}</small><div v-if="canRevoke&&!t.revokedAt"><template v-if="confirm===t.id"><span>立即使此 Token 失效？</span><button class="btn danger" :disabled="busy" @click="emit('revoke',t.id);confirm=''">确认撤销</button><button class="btn" @click="confirm=''">取消</button></template><button v-else class="btn" :disabled="busy" @click="confirm=t.id">撤销</button></div></div>
  </article>
 </div>
</template>
<style scoped>
.token-list{display:grid;gap:14px}.empty{padding:24px;color:var(--text-2);text-align:center}article{padding:20px;border:1px solid var(--border);border-radius:12px;background:var(--panel);min-width:0}.heading,.foot{display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap}.heading strong{font-size:14px}.heading small{display:block;font-family:monospace;font-size:11px;color:var(--text-2);margin-top:6px}.heading>span{font-size:12px;color:var(--text-2)}.heading>span.valid{color:var(--ok)}p{font-size:12px;color:var(--text-2);line-height:1.8;overflow-wrap:anywhere}.actions{display:flex;gap:6px;flex-wrap:wrap;margin:12px 0}.actions span{font-size:11px;background:var(--bg);border-radius:5px;padding:4px 7px}.foot{border-top:1px solid var(--border);padding-top:13px;margin-top:16px}.foot small{font-size:11px;color:var(--text-2);line-height:1.8}.foot>div{display:flex;gap:7px;align-items:center;flex-wrap:wrap;font-size:12px}.btn{font-size:12px}
</style>
