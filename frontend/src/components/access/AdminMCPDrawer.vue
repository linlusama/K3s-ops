<script setup lang="ts">
import {ref,watch,computed} from 'vue'
import {mcpApi,type MCPToken,type MCPOptions} from '../../api/mcp'
import type {AccessUser} from '../../api/access'
import DetailDrawer from '../common/DetailDrawer.vue'
import MCPTokenList from './MCPTokenList.vue'
const props=defineProps<{user:AccessUser|null}>(),emit=defineEmits<{close:[]}>()
const tokens=ref<MCPToken[]>([]),error=ref(''),busy=ref(false),options=ref<MCPOptions>()
const canRevoke=computed(()=>options.value?.transportAllowed??options.value?.secure??false)
let request=0
async function load(){const id=props.user?.id,ticket=++request;tokens.value=[];error.value='';if(!id)return;busy.value=true;try{const [rows,o]=await Promise.all([mcpApi.adminTokens(id),mcpApi.options()]);if(ticket===request){tokens.value=rows;options.value=o}}catch(e){if(ticket===request)error.value=(e as Error).message}finally{if(ticket===request)busy.value=false}}
watch(()=>props.user?.id,load)
async function revoke(id:string){const owner=props.user?.id;if(!owner)return;busy.value=true;try{await mcpApi.adminRevoke(owner,id);await load()}catch(e){error.value=(e as Error).message}finally{busy.value=false}}
</script>
<template><DetailDrawer :open="!!user" title="成员 MCP Token" :subtitle="user?(user.displayName||user.username)+' · '+user.username:''" @close="emit('close')"><p class="note">可查看凭据范围、使用时间并撤销。管理员不能查看或恢复 Token 原文。成员停用、密码重置和角色变更同样实时影响 MCP 权限。</p><p v-if="error" class="form-error" role="alert">{{error}}</p><p v-if="options&&!canRevoke" class="note">请从平台配置的入口登录后撤销：<a :href="options.publicURL+'/access'">打开平台入口</a></p><p v-if="busy">正在处理…</p><MCPTokenList :tokens="tokens" :busy="busy" :can-revoke="canRevoke" @revoke="revoke"/></DetailDrawer></template>
<style scoped>.note{font-size:12px;color:var(--text-2);line-height:1.9;margin:0 0 22px}</style>
