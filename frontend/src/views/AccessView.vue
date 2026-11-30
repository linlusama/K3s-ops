<script setup lang="ts">
import SearchField from '../components/common/SearchField.vue'
import { computed, onMounted, ref } from 'vue'
import { accessApi, type AccessData, type AccessUser, type AccessRole } from '../api/access'
import { useAuthStore } from '../stores/auth'
import { toast } from '../utils/toast'
import AdminMCPDrawer from '../components/access/AdminMCPDrawer.vue'
import OpsIcon from '../components/common/OpsIcon.vue'
import OpsSelect from '../components/common/OpsSelect.vue'
import UserRolePicker from '../components/access/UserRolePicker.vue'
import {userRoleIds,sameRoleSet,accountMatches,scopeRestricted,applicationScopeText} from '../utils/accessRoles'
import DetailDrawer from '../components/common/DetailDrawer.vue'
import EmptyState from '../components/common/EmptyState.vue'
import ListPager from '../components/common/ListPager.vue'
import { pageWindow, businessMeta } from '../utils/business'
const auth=useAuthStore(),data=ref<AccessData>({users:[],roles:[],capabilities:[]}),tab=ref<'users'|'roles'>('users'),query=ref(''),page=ref(1)
const tokenUser=ref<AccessUser|null>(null)
const loading=ref(true),error=ref(''),busy=ref(false),formError=ref(''),isNew=ref(false),password=ref('')
const user=ref<AccessUser|null>(null),role=ref<AccessRole|null>(null),confirmation=ref<{type:'user'|'role';id:string;name:string}|null>(null)
const pageOrder=['overview','applications','operations','entries','environments','workloads','nodes','network','ingresses','storage','config','nacos','observability','settings','search']
const pages=computed(()=>data.value.capabilities.filter(p=>p.id.startsWith('page.')).sort((a,b)=>pageOrder.indexOf(a.id.slice(5))-pageOrder.indexOf(b.id.slice(5))))
const actions=computed(()=>data.value.capabilities.filter(p=>!p.id.startsWith('page.')))
const filteredUsers=computed(()=>data.value.users.filter(u=>accountMatches(u,data.value.roles,query.value)))
const userPage=computed(()=>pageWindow(filteredUsers.value,page.value))
const filteredRoles=computed(()=>data.value.roles.filter(r=>[r.id,r.name].join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const restrictedRole=computed(()=>scopeRestricted(role.value?.scope))
const applicationTypeSelection=computed({get:()=>role.value?.scope?.applicationTypes?.join(',')||'all',set:(v:string)=>{if(role.value?.scope)role.value.scope.applicationTypes=v==='all'?[]:v.split(',')}})
const globalPermissions=computed(()=>data.value.scopeOptions?.globalPermissions||[])
const scopeBusinesses=computed(()=>[...new Set([...(data.value.scopeOptions?.businesses||[]),...(role.value?.scope?.businesses||[])])])
const scopeNamespaces=computed(()=>[...new Set([...(data.value.scopeOptions?.namespaces||[]),...(role.value?.scope?.namespaces||[])])].sort())
function scopeText(r?:AccessRole){const s=r?.scope;return `${!s||s.allBusinesses?'全部业务':s.businesses.map(b=>businessMeta(b).name).join('、')||'未授权业务'} · ${!s||s.allNamespaces?'全部命名空间':s.namespaces.join('、')||'未授权命名空间'} · ${applicationScopeText(s)}`}
function rolePages(r:AccessRole){const restricted=scopeRestricted(r.scope);return r.permissions.filter(p=>p.startsWith('page.')&&(!restricted||!globalPermissions.value.includes(p)))}
function scopeBlocked(id:string){return restrictedRole.value&&globalPermissions.value.includes(id)}
const availableActions=computed(()=>actions.value.filter(a=>!scopeBlocked(a.id)&&a.pages?.some(p=>role.value?.permissions.includes('page.'+p)&&!scopeBlocked('page.'+p))))
const enabledCount=computed(()=>data.value.users.filter(u=>!u.disabled).length)
const selectedPages=computed(()=>role.value?.permissions.filter(p=>p.startsWith('page.')&&!scopeBlocked(p)).length||0)
function roleName(id:string){return data.value.roles.find(r=>r.id===id)?.name||id}
function members(id:string){return data.value.users.filter(u=>userRoleIds(u).includes(id)).length}
async function load(){error.value='';try{data.value=await accessApi.list()}catch(e){error.value=(e as Error).message}finally{loading.value=false}}
onMounted(load)
function changeTab(v:'users'|'roles'){tab.value=v;query.value='';page.value=1}
function editUser(u?:AccessUser){formError.value='';password.value='';isNew.value=!u;user.value=u?{...u,roles:userRoleIds(u)}:{username:'',displayName:'',role:'',roles:[],disabled:false}}
function editRole(r?:AccessRole,copy=false){formError.value='';isNew.value=!r||copy;role.value=r?{...r,id:copy?'':r.id,name:copy?r.name+'（副本）':r.name,builtin:copy?false:r.builtin,permissions:r.permissions.filter(p=>data.value.capabilities.some(c=>c.id===p))}:{id:'',name:'',permissions:[],builtin:false};role.value.scope=r?.scope?JSON.parse(JSON.stringify(r.scope)):{allBusinesses:!!r,businesses:[],allNamespaces:!!r,namespaces:[]}}
const dependencies:Record<string,string[]>={'applications.configure':['jenkins.read','jenkins.trigger'],'applications.create':['jenkins.read','jenkins.trigger'],'jenkins.trigger':['jenkins.read'],'jenkins.rollback':['jenkins.read'],'config.write':['config.read'],'nacos.write':['nacos.read'],'scale.execute':['scale.plan']}
function setPermission(id:string,checked:boolean){
 if(!role.value||role.value.builtin)return
 if(scopeBlocked(id))return
 const selected=new Set(role.value.permissions)
 if(checked){selected.add(id);for(const p of dependencies[id]||[])selected.add(p)}else{selected.delete(id);for(const [p,deps] of Object.entries(dependencies))if(deps.includes(id))selected.delete(p)}
 for(const a of actions.value){if(!a.pages?.some(p=>selected.has('page.'+p)))selected.delete(a.id)}
 role.value.permissions=[...selected]
}
function selectPages(all:boolean){if(!role.value)return;role.value.permissions=all?[...new Set([...role.value.permissions,...pages.value.filter(p=>!scopeBlocked(p.id)).map(p=>p.id)])]:[]}
async function saveUser(){
 if(!user.value||busy.value)return
 const selected=userRoleIds(user.value)
 if(!selected.length){formError.value='请至少关联一个角色';return}
 busy.value=true;formError.value=''
 try{
  const selfReset=user.value.username===auth.username&&(!!password.value||!sameRoleSet(selected,auth.roles))
  await accessApi.saveUser({...user.value,role:selected[0]!,roles:selected},password.value,isNew.value)
  user.value=null;password.value='';toast('账号已保存','ok')
  if(selfReset){await auth.logout();window.location.assign('/login');return}
  await load()
 }catch(e){formError.value=(e as Error).message}finally{busy.value=false}
}
async function saveRole(){if(!role.value||busy.value)return;busy.value=true;formError.value='';try{await accessApi.saveRole(role.value,isNew.value);role.value=null;toast('角色权限已保存，即时生效','ok');await load()}catch(e){formError.value=(e as Error).message}finally{busy.value=false}}
function askDelete(type:'user'|'role',id:string,name:string){formError.value='';confirmation.value={type,id,name}}
async function remove(){if(!confirmation.value||busy.value)return;busy.value=true;formError.value='';try{const c=confirmation.value;await(c.type==='user'?accessApi.deleteUser(c.id):accessApi.deleteRole(c.id));confirmation.value=null;await load();toast('已删除','ok')}catch(e){formError.value=(e as Error).message}finally{busy.value=false}}
</script>
<template>
 <div class="page-container access-page"><AdminMCPDrawer :user="tokenUser" @close="tokenUser=null"/>
  <div class="page-heading"><div><h1>账号与权限</h1><p>按成员职责分配页面、功能、业务与命名空间权限</p></div><button class="btn primary" :disabled="loading||!!error" @click="tab==='users'?editUser():editRole()"><OpsIcon name="plus" :size="16"/>{{tab==='users'?'新增账号':'新增角色'}}</button></div>
  <div class="access-summary"><div><span>启用账号</span><strong>{{enabledCount}}<small> / {{data.users.length}}</small></strong></div><div><span>角色</span><strong>{{data.roles.length}}<small> 个</small></strong></div><div class="summary-note"><OpsIcon name="shield"/><p>授权同时作用于页面与接口。<br><span>仅管理员可维护账号和角色。</span></p></div></div>
  <div class="access-toolbar"><div class="segmented"><button :aria-pressed="tab==='users'" @click="changeTab('users')">账号管理</button><button :aria-pressed="tab==='roles'" @click="changeTab('roles')">角色与权限</button></div><SearchField class="search-field" v-model="query" :label="tab==='users'?'搜索账号':'搜索角色'" :placeholder="tab==='users'?'搜索账号、姓名或角色':'搜索角色名称或标识'" @update:model-value="page=1"/></div>
  <div v-if="error" class="form-error" role="alert">{{error}} <button class="btn" @click="load">重试</button></div>
  <div v-else-if="loading" class="panel loading-state">正在读取账号与权限…</div>
  <template v-else-if="tab==='users'">
   <div class="panel accounts-table"><table class="data"><thead><tr><th>账号</th><th>角色</th><th>状态</th><th>操作</th></tr></thead><tbody><tr v-for="u in userPage.items" :key="u.username"><td><div class="account-identity"><span class="account-avatar">{{(u.displayName||u.username).slice(0,1).toUpperCase()}}</span><div><strong>{{u.displayName||u.username}}</strong><small>{{u.username}}<span v-if="u.username===auth.username" class="self-label">当前账号</span></small></div></div></td><td><div class="role-chips"><span v-for="id in userRoleIds(u).slice(0,3)" :key="id" class="role-chip" :title="roleName(id)">{{roleName(id)}}</span><span v-if="userRoleIds(u).length>3" class="role-chip" :title="userRoleIds(u).map(roleName).join('、')">+{{userRoleIds(u).length-3}}</span></div></td><td><span class="account-status" :class="{disabled:u.disabled}"><i></i>{{u.disabled?'已停用':'启用中'}}</span></td><td><div class="row-actions"><button class="btn" @click="editUser(u)">编辑账号</button><button v-if="u.id" class="btn" @click="tokenUser=u">MCP Token</button><button v-if="u.username!==auth.username" class="btn" @click="askDelete('user',u.username,u.displayName||u.username)">删除</button></div></td></tr></tbody></table><EmptyState v-if="!filteredUsers.length" title="没有匹配的账号" desc="试试其他账号名、姓名或角色名称。" /></div>
   <ListPager v-model:page="page" :total="filteredUsers.length" />
  </template>
  <template v-else><div class="role-grid"><article v-for="r in filteredRoles" :key="r.id" class="role-card"><div class="role-heading"><span class="role-icon"><OpsIcon name="shield" :size="20"/></span><span class="role-kind">{{r.builtin?'内置角色':'自定义角色'}}</span></div><h2>{{r.name}}</h2><p class="role-id">{{r.id}}</p><div class="role-counts"><span>{{members(r.id)}} 个账号</span><span>{{rolePages(r).length}} 个页面</span></div><p class="role-scope">{{scopeText(r)}}</p><div class="role-preview"><span v-for="p in pages.filter(p=>rolePages(r).includes(p.id)).slice(0,4)" :key="p.id">{{p.name}}</span><span v-if="rolePages(r).length>4">…</span><span v-if="!r.permissions.length">尚未分配权限</span></div><div class="role-actions"><button class="btn" @click="editRole(r)">{{r.builtin?'查看权限':'编辑权限'}}</button><button class="btn" @click="editRole(r,true)">复制</button><button v-if="!r.builtin" class="btn" :disabled="members(r.id)>0" :title="members(r.id)?'请先调整使用此角色的账号':''" @click="askDelete('role',r.id,r.name)">删除</button></div></article></div><EmptyState v-if="!filteredRoles.length" title="没有匹配的角色" /></template>
  <p class="access-footnote">内置角色保留现有访问能力，可复制后调整。业务与命名空间按交集授权；公共服务需单独选择。角色范围变更会即时作用于后续接口请求。</p>
  <DetailDrawer :open="!!user" :title="isNew?'新增账号':'编辑账号'" subtitle="一个账号可关联多个角色，功能合并，数据范围按角色分别生效" @close="!busy&&(user=null)">
   <form v-if="user" id="account-form" class="access-form" @submit.prevent="saveUser">
    <label>登录账号<input v-model="user.username" class="field" :disabled="!isNew" required pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]{1,63}" maxlength="64" autocomplete="off" placeholder="例如 zhangsan"><small>2–64 位字母、数字、点、横线或下划线；创建后不可更改。</small></label>
    <label>显示名称<input v-model="user.displayName" class="field" maxlength="32" placeholder="例如 张三"></label>
    <UserRolePicker v-model="user.roles" :roles="data.roles" :global-permissions="globalPermissions" :disabled="busy" :locked="user.username===auth.username&&!isNew?['admin']:[]"/>
    <label>{{isNew?'初始密码':'重置密码'}}<input v-model="password" type="password" class="field" :required="isNew" minlength="12" maxlength="72" autocomplete="new-password" :placeholder="isNew?'至少 12 位':'不修改请留空'"><small>{{isNew?'请将初始密码通过安全渠道交给成员。':'设置新密码后，该账号原有登录会立即失效。'}}</small></label>
    <label class="toggle-row"><span><strong>允许登录</strong><small>{{user.disabled?'账号已停用，原有会话将失效':'账号可以使用所分配角色的功能'}}</small></span><input :checked="!user.disabled" :disabled="user.username===auth.username&&!isNew" type="checkbox" role="switch" @change="user.disabled=!($event.target as HTMLInputElement).checked"></label>
    <p v-if="formError" class="form-error" role="alert">{{formError}}</p>
   </form>
   <template #footer><button class="btn" :disabled="busy" @click="user=null">取消</button><button type="submit" form="account-form" class="btn primary" :disabled="busy||!user||!userRoleIds(user).length">{{busy?'保存中…':'保存账号'}}</button></template>
  </DetailDrawer>
  <DetailDrawer :open="!!role" :title="role?.builtin?'查看内置角色':isNew?'新增角色':'编辑角色权限'" subtitle="先选择页面，再按需开放页面内的功能" wide @close="!busy&&(role=null)">
   <form v-if="role" id="role-form" class="access-form" @submit.prevent="saveRole">
    <div class="role-fields"><label>角色名称<input v-model="role.name" class="field" :disabled="role.builtin" required maxlength="32" placeholder="例如 业务发布人员"></label><label>角色标识<input v-model="role.id" class="field" :disabled="!isNew" required pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]{1,63}" maxlength="64" placeholder="例如 release-team"></label></div>
    <div v-if="role.builtin" class="access-notice">内置角色不可直接修改，使用“复制”创建可调整的角色。{{role.id==='admin'?'管理员还拥有账号与角色管理权限。':''}}</div>
    <section v-if="role.scope" class="scope-editor" aria-label="数据授权范围">
      <div class="permissions-heading"><h3>数据范围</h3><span>业务 ∩ 命名空间 ∩ 应用类型</span></div>
      <p class="scope-description">成员只能访问同时满足业务、命名空间和应用类型范围的资源。公共服务不随业务自动开放。</p>
      <div class="scope-section"><div class="scope-section-title"><strong>业务范围</strong><label class="scope-all"><input v-model="role.scope.allBusinesses" type="checkbox" :disabled="role.builtin">全部业务（含以后新增）</label></div>
       <div v-if="!role.scope.allBusinesses" class="scope-options"><label v-for="b in scopeBusinesses" :key="b" :class="{selected:role.scope.businesses.includes(b)}"><input v-model="role.scope.businesses" type="checkbox" :value="b" :disabled="role.builtin"><span>{{businessMeta(b).name}}<small>{{b}}</small></span></label></div>
       <p v-if="!role.scope.allBusinesses&&!role.scope.businesses.length" class="scope-empty">尚未选择业务，此角色无法访问业务资源。</p>
      </div>
      <div class="scope-section"><div class="scope-section-title"><strong>命名空间范围</strong><label class="scope-all"><input v-model="role.scope.allNamespaces" type="checkbox" :disabled="role.builtin">全部命名空间（含以后新增）</label></div>
       <div v-if="!role.scope.allNamespaces" class="scope-options namespaces"><label v-for="ns in scopeNamespaces" :key="ns" :class="{selected:role.scope.namespaces.includes(ns)}"><input v-model="role.scope.namespaces" type="checkbox" :value="ns" :disabled="role.builtin"><span>{{ns}}<small v-if="!data.scopeOptions?.namespaces.includes(ns)">当前集群中不存在</small></span></label></div>
       <p v-if="!role.scope.allNamespaces&&!role.scope.namespaces.length" class="scope-empty">尚未选择命名空间，此角色无法访问业务资源。</p>
      </div>
      <div class="scope-section"><div class="scope-section-title"><strong>应用类型</strong></div><OpsSelect class="application-type-select" v-model="applicationTypeSelection" label="授权应用类型" :disabled="role.builtin" :options="[{value:'all',label:'全部应用类型'},{value:'frontend',label:'仅前端应用'},{value:'backend',label:'仅后端应用'},{value:'frontend,backend',label:'前端和后端（已分类）'}]"/><p class="scope-description">前端角色按服务端应用类型校验；未确认类型的应用不会取得前端发布权限。</p></div>
      <div class="scope-result"><OpsIcon name="shield" :size="16"/><span>{{scopeText(role)}}</span></div>
      <p v-if="restrictedRole" class="scope-description">节点管理、全局观测、Nacos 和平台设置需要完整数据范围，受限角色不开放这些页面。共享资源需覆盖全部关联业务；未关联资源在指定业务范围内不可见。</p>
    </section>
    <div class="permissions-heading"><h3>页面访问 <small>{{selectedPages}} 项已选</small></h3><div v-if="!role.builtin"><button type="button" class="btn" @click="selectPages(true)">全选页面</button><button type="button" class="btn" @click="selectPages(false)">清空</button></div></div>
    <div class="page-permissions"><label v-for="p in pages" :key="p.id" :class="{selected:role.permissions.includes(p.id)}"><input type="checkbox" :checked="role.permissions.includes(p.id)&&!scopeBlocked(p.id)" :disabled="role.builtin||scopeBlocked(p.id)" @change="setPermission(p.id,($event.target as HTMLInputElement).checked)"><span>{{p.name}}<small v-if="scopeBlocked(p.id)" class="scope-requires">需要完整数据范围</small></span></label></div>
    <div class="permissions-heading"><h3>功能权限</h3><span>未勾选的功能不可使用</span></div>
    <div v-if="!availableActions.length" class="access-notice">选择页面后，会在这里显示可分配的功能权限。</div>
    <div class="action-permissions"><label v-for="a in availableActions" :key="a.id"><input type="checkbox" :checked="role.permissions.includes(a.id)&&!scopeBlocked(a.id)" :disabled="role.builtin||scopeBlocked(a.id)" @change="setPermission(a.id,($event.target as HTMLInputElement).checked)"><span><strong>{{a.name}}</strong><small>{{a.pages?.filter(p=>role?.permissions.includes('page.'+p)).map(p=>pages.find(c=>c.id==='page.'+p)?.name).join(' · ')}}</small></span><span class="permission-kind">{{a.id.endsWith('.read')?'查看':'操作'}}</span></label></div>
    <p class="access-footnote">发布、回滚等操作会自动勾选所需的读取权限。取消页面后，该页面独有的操作权限也会一并移除。</p>
    <p v-if="!selectedPages" class="access-notice">尚未选择页面。使用此角色的账号将无法进入任何业务页面。</p><p v-if="formError" class="form-error" role="alert">{{formError}}</p>
   </form>
   <template #footer><button class="btn" :disabled="busy" @click="role=null">{{role?.builtin?'关闭':'取消'}}</button><button v-if="!role?.builtin" type="submit" form="role-form" class="btn primary" :disabled="busy">{{busy?'保存中…':'保存权限'}}</button></template>
  </DetailDrawer>
  <DetailDrawer :open="!!confirmation" title="确认删除" @close="!busy&&(confirmation=null)"><div v-if="confirmation" class="delete-notice"><OpsIcon name="alert"/><h3>删除{{confirmation.type==='user'?'账号':'角色'}}“{{confirmation.name}}”？</h3><p>{{confirmation.type==='user'?'该账号将无法登录，原有会话立即失效。已有操作记录仍会保留。':'删除后无法再将此角色分配给账号。'}}</p><p v-if="formError" class="form-error" role="alert">{{formError}}</p></div><template #footer><button class="btn" :disabled="busy" @click="confirmation=null">取消</button><button class="btn danger" :disabled="busy" @click="remove">{{busy?'删除中…':'确认删除'}}</button></template></DetailDrawer>
 </div>
</template>
<style scoped>
.role-chips{display:flex;flex-wrap:wrap;gap:6px;max-width:360px}.role-chips .role-chip{max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}

.role-scope{font-size:12px;color:var(--text-2);line-height:1.7;margin:14px 0 0;overflow-wrap:anywhere}.scope-editor{border:1px solid var(--border);border-radius:12px;padding:20px;background:var(--panel)}.scope-description{font-size:12px;color:var(--text-2);line-height:1.8;margin:12px 0}.scope-section{border-top:1px solid var(--border);padding-top:18px;margin-top:18px}.scope-section-title{display:flex;justify-content:space-between;gap:12px;align-items:center;flex-wrap:wrap;font-size:13px}.access-form .scope-all{flex-direction:row!important;align-items:center;font-size:12px!important;color:var(--text-2)}.scope-options{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:8px;margin-top:14px}.access-form .scope-options label{flex-direction:row!important;align-items:center;border:1px solid var(--border);border-radius:8px;padding:10px;cursor:pointer;min-width:0;font-size:12px}.scope-options label.selected{background:var(--bg);border-color:var(--control-hover)}.scope-options span{overflow-wrap:anywhere}.scope-options small{display:block;font-size:10px}.scope-empty{font-size:12px;color:var(--warn);margin:12px 0 0}.scope-result{display:flex;align-items:flex-start;gap:9px;border-top:1px solid var(--border);padding-top:16px;margin-top:20px;font-size:12px;line-height:1.8;overflow-wrap:anywhere}.scope-requires{display:block;font-size:10px!important}.scope-result svg{flex-shrink:0;margin-top:3px}@media(max-width:700px){.scope-options{grid-template-columns:1fr 1fr}.scope-editor{padding:15px}}.access-page{max-width:1500px;margin:auto}.access-summary{display:flex;gap:44px;align-items:center;padding:4px 0 27px;border-bottom:1px solid var(--border);margin-bottom:26px}.access-summary>div>span{font-size:12px;color:var(--text-2)}.access-summary strong{display:block;font-size:30px;font-weight:550;margin-top:9px;line-height:1.3}.access-summary strong small{font-size:13px;color:var(--text-2);font-weight:400}.summary-note{margin-left:auto;display:flex;gap:13px;align-items:center;color:var(--text-2);font-size:12px;line-height:1.8}.summary-note p{margin:0}.summary-note span{color:var(--text-2)}.access-toolbar{display:flex;justify-content:space-between;gap:20px;margin-bottom:22px}.search-field{max-width:300px;width:100%}.accounts-table{overflow:auto}.accounts-table table{min-width:650px}.account-identity{display:flex;gap:12px;align-items:center}.account-avatar{width:36px;height:36px;display:grid;place-items:center;border:1px solid var(--border);border-radius:11px;background:var(--bg);font-weight:600;color:var(--text-2)}.account-identity strong{font-size:13px;display:block}.account-identity small{display:block;font-size:12px;color:var(--text-2);margin-top:5px}.self-label{font-size:10px;background:var(--bg);padding:2px 5px;border-radius:4px;margin-left:8px}.role-chip{display:inline-flex;background:var(--bg);border:1px solid var(--border);border-radius:6px;padding:4px 8px;font-size:12px}.account-status{font-size:12px;color:var(--ok);display:flex;align-items:center;gap:7px}.account-status i{height:6px;width:6px;border-radius:50%;background:currentColor}.account-status.disabled{color:var(--text-2)}.row-actions{display:flex;gap:8px}.row-actions .btn{font-size:12px}.role-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:18px}.role-card{padding:22px;border:1px solid var(--border);border-radius:14px;background:var(--panel);display:flex;flex-direction:column;min-width:0;transition:box-shadow .18s}.role-card:hover{box-shadow:var(--card-shadow)}.role-heading{display:flex;align-items:center;justify-content:space-between}.role-icon{width:37px;height:37px;background:var(--bg);border:1px solid var(--border);border-radius:11px;display:grid;place-items:center;color:var(--text-2)}.role-kind,.role-id{font-size:11px;color:var(--text-2)}.role-card h2{font-size:17px;margin:20px 0 6px;overflow-wrap:anywhere}.role-id{margin:0 0 16px}.role-counts{display:flex;gap:18px;font-size:12px;color:var(--text-2)}.role-preview{display:flex;flex-wrap:wrap;gap:6px;margin:18px 0 22px;min-height:23px;flex:1}.role-preview span{font-size:11px;border-radius:4px;padding:3px 6px;background:var(--bg);align-self:flex-start}.role-actions{display:flex;gap:7px;border-top:1px solid var(--border);padding-top:17px;flex-wrap:wrap}.role-actions .btn{font-size:12px}.access-footnote{font-size:12px;color:var(--text-2);line-height:1.8;margin-top:22px}.access-form{display:flex;flex-direction:column;gap:24px}.access-form label:not(.toggle-row),.form-control{display:flex;flex-direction:column;gap:9px;font-size:13px}.access-form small,.form-control small{font-size:12px;color:var(--text-2);line-height:1.7}.access-form input[type=checkbox]{width:17px;height:17px;accent-color:var(--text-1);flex-shrink:0;cursor:pointer}.access-form input:disabled{cursor:default}.toggle-row{padding:18px;border:1px solid var(--border);border-radius:10px;display:flex;align-items:center;justify-content:space-between;gap:15px}.toggle-row strong{font-size:13px;font-weight:550}.toggle-row small{display:block;margin-top:5px}.role-fields{display:grid;grid-template-columns:1fr 1fr;gap:20px}.access-notice{background:var(--bg);border:1px solid var(--border);border-radius:9px;padding:14px 16px;font-size:12px;color:var(--text-2);line-height:1.8;margin:0}.permissions-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:4px}.permissions-heading h3{font-size:15px;margin:0}.permissions-heading h3 small{margin-left:7px;font-weight:400}.permissions-heading>span{font-size:12px;color:var(--text-2)}.permissions-heading .btn{font-size:12px;padding:6px 10px;margin-left:7px}.page-permissions{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}.page-permissions label{flex-direction:row!important;align-items:center;padding:12px;border:1px solid var(--border);border-radius:8px;cursor:pointer}.page-permissions label.selected{border-color:var(--control-hover);background:var(--bg)}.action-permissions{display:grid;grid-template-columns:1fr 1fr;gap:0 22px}.action-permissions label{flex-direction:row!important;align-items:center;border-bottom:1px solid var(--border);padding:15px 0}.action-permissions label>span:nth-child(2){flex:1}.action-permissions strong{display:block;font-size:13px;font-weight:500}.action-permissions small{display:block;margin-top:3px;font-size:11px}.permission-kind{font-size:10px;color:var(--text-2);padding:3px 6px;background:var(--bg);border-radius:4px;white-space:nowrap}.delete-notice h3{font-size:17px;overflow-wrap:anywhere}.delete-notice p{font-size:13px;line-height:1.9;color:var(--text-2)}.loading-state{padding:40px;text-align:center;color:var(--text-2)}@media(max-width:1100px){.role-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}@media(max-width:700px){.role-grid,.role-fields,.action-permissions{grid-template-columns:1fr}.page-permissions{grid-template-columns:repeat(2,minmax(0,1fr))}.access-toolbar{flex-wrap:wrap}.search-field{max-width:none}.summary-note{display:none}.access-summary{gap:50px}}
.application-type-select{margin-top:12px;max-width:340px;width:100%}
</style>
