<script setup lang="ts">
import {computed,ref} from 'vue'
import type {AccessRole} from '../../api/access'
import {businessMeta} from '../../utils/business'
import {scopeRestricted,applicationScopeText} from '../../utils/accessRoles'
import SearchField from '../common/SearchField.vue'
import OpsIcon from '../common/OpsIcon.vue'
const props=withDefaults(defineProps<{modelValue?:string[];roles:AccessRole[];locked?:string[];disabled?:boolean;globalPermissions?:string[]}>(),{modelValue:()=>[],locked:()=>[],globalPermissions:()=>[]})
const emit=defineEmits<{'update:modelValue':[ids:string[]]}>()
const query=ref('')
const selected=computed(()=>new Set(props.modelValue))
const selectedRoles=computed(()=>props.roles.filter(role=>selected.value.has(role.id)))
const filtered=computed(()=>{const terms=query.value.normalize('NFKC').trim().toLowerCase().split(/\s+/).filter(Boolean);return props.roles.filter(r=>terms.every(t=>[r.id,r.name,scopeText(r)].join(' ').normalize('NFKC').toLowerCase().includes(t)))})
const pageCount=computed(()=>new Set(props.roles.filter(r=>selected.value.has(r.id)).flatMap(r=>r.permissions.filter(p=>p.startsWith('page.')&&(!scopeRestricted(r.scope)||!props.globalPermissions.includes(p))))).size)
function scopeText(role:AccessRole){const s=role.scope;return `${!s||s.allBusinesses?'全部业务':s.businesses.map(b=>businessMeta(b).name).join('、')||'未授权业务'} · ${!s||s.allNamespaces?'全部名称空间':s.namespaces.join('、')||'未授权名称空间'} · ${applicationScopeText(s)}`}
function toggle(id:string,checked:boolean){if(props.disabled||props.locked.includes(id)||checked&&selected.value.size>=32)return;emit('update:modelValue',checked?[...props.modelValue,id]:props.modelValue.filter(value=>value!==id))}
function clear(){if(!props.disabled)emit('update:modelValue',props.modelValue.filter(id=>props.locked.includes(id)))}
function filterKey(event:KeyboardEvent){if(event.key==='Enter'&&!event.isComposing)event.preventDefault()}
</script>
<template>
 <section class="user-role-picker" aria-label="分配多个角色">
  <header><div><strong>关联角色</strong><span aria-live="polite">已选 {{selected.size}} 个 · {{pageCount}} 个页面权限</span></div><button type="button" class="btn" :disabled="disabled||!modelValue.some(id=>!locked.includes(id))" @click="clear">清空已选</button></header>
  <p>可以同时关联多个角色。功能权限合并，各角色的业务与名称空间范围分别生效。</p>
  <div v-if="selectedRoles.length" class="selected-roles" aria-label="已关联角色"><span v-for="item in selectedRoles" :key="item.id" class="selected-role" :title="scopeText(item)"><span>{{item.name}}</span><button v-if="!locked.includes(item.id)" type="button" :disabled="disabled" :aria-label="'取消关联 '+item.name" @click="toggle(item.id,false)"><OpsIcon name="close" :size="12"/></button></span></div>
  <SearchField v-model="query" class="role-search" label="筛选可分配角色" placeholder="搜索角色、业务或名称空间" :disabled="disabled" @keydown="filterKey"/>
  <div class="role-choices"><label v-for="item in filtered" :key="item.id" class="role-choice" :class="{selected:selected.has(item.id),locked:locked.includes(item.id)}"><input type="checkbox" :aria-label="'关联角色 '+item.name+' ('+item.id+')'" :checked="selected.has(item.id)" :disabled="disabled||locked.includes(item.id)||!selected.has(item.id)&&selected.size>=32" @change="toggle(item.id,($event.target as HTMLInputElement).checked)"><span><span class="role-title"><strong>{{item.name}}</strong><small>{{item.builtin?'内置':'自定义'}}</small></span><code>{{item.id}}</code><span class="role-range">{{scopeText(item)}}</span><span v-if="locked.includes(item.id)" class="role-range">当前管理员角色需保留</span></span></label><p v-if="!filtered.length" class="no-roles">没有匹配的角色，试试角色标识或名称。</p></div>
  <p v-if="!modelValue.length" class="selection-required" role="status">至少选择一个角色，才能保存账号。</p><p class="session-note">调整关联角色后，此账号需重新登录；其他账号不受影响。</p>
 </section>
</template>
<style scoped>
.selected-roles{display:flex;flex-wrap:wrap;gap:6px;max-height:88px;overflow:auto;margin-bottom:13px}.selected-role{display:inline-flex;align-items:center;gap:6px;max-width:100%;border:1px solid var(--control-border);background:var(--primary-weak);border-radius:6px;padding:4px 7px;font-size:11px}.selected-role>span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.selected-role button{display:flex;align-items:center;justify-content:center;border:0;border-radius:3px;padding:2px;background:transparent;color:var(--text-2)}.selected-role button:hover{background:var(--surface-selected)}
.user-role-picker{padding:18px;border:1px solid var(--border);border-radius:12px;background:var(--panel)}header{display:flex;align-items:center;justify-content:space-between;gap:12px}header strong{display:block;font-size:14px}header span{display:block;font-size:12px;color:var(--text-2);margin-top:4px}header .btn{font-size:11px;min-height:31px;padding:5px 9px}p{font-size:12px;line-height:1.8;color:var(--text-2);margin:13px 0}.role-search{width:100%;margin-bottom:12px}.role-choices{display:grid;gap:8px;max-height:320px;overflow:auto;padding:2px}.role-choice{display:flex!important;flex-direction:row!important;align-items:flex-start;gap:12px!important;padding:12px;border:1px solid var(--border);border-radius:9px;cursor:pointer;transition:border-color 140ms,background 140ms}.role-choice.selected{background:var(--primary-weak);border-color:var(--control-hover)}.role-choice input{margin:3px 0 0;width:16px;height:16px;accent-color:var(--primary);flex-shrink:0}.role-choice>span{display:block;min-width:0;flex:1}.role-title{display:flex;gap:8px;align-items:center;justify-content:space-between}.role-title strong{font-size:13px;font-weight:550}.role-title small{font-size:10px;color:var(--text-2);white-space:nowrap}.role-choice code{font-family:var(--mono);font-size:11px;color:var(--text-2);display:block;margin:4px 0;overflow-wrap:anywhere}.role-range{display:block;font-size:11px;line-height:1.8;color:var(--text-2);overflow-wrap:anywhere}.locked{cursor:default}.no-roles{text-align:center;padding:20px 8px}.selection-required{color:var(--danger)}.session-note{margin-bottom:0;font-size:11px}@media(max-width:600px){.user-role-picker{padding:13px}.role-choice{padding:10px}}
</style>
