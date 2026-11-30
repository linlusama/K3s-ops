import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { authApi } from '../api/endpoints'
import { getToken, setToken, clearToken, HttpError } from '../api/http'

import type { DataScope } from '../api/access'
import {scopeRestricted,scopeAllows,userRoleIds} from '../utils/accessRoles'

export const useAuthStore = defineStore('auth', () => {
  const username=ref(''),role=ref(''),roleName=ref(''),permissions=ref<string[]>([]),loggedIn=ref(!!getToken())
  const roles=ref<string[]>([])
  const dataScope=ref<DataScope|null>(null)
  const actionScopes=ref<Record<string,DataScope|null>>({})
  const restoreError=ref('')
  const restricted=computed(()=>scopeRestricted(dataScope.value))
  const accessKey=computed(()=>JSON.stringify([username.value,roles.value,permissions.value,dataScope.value,actionScopes.value]))
  let generation=0
  let pending:Promise<void>|null=null
  function apply(d:{username:string;role:string;roles?:string[];roleName:string;permissions:string[];scope?:DataScope|null;actionScopes?:Record<string,DataScope|null>}){restoreError.value='';dataScope.value=d.scope||null;actionScopes.value=d.actionScopes||{};username.value=d.username;role.value=d.role;roles.value=userRoleIds(d);roleName.value=d.roleName;permissions.value=d.permissions||[];loggedIn.value=true}
  async function login(user:string,password:string){const epoch=++generation;pending=null;const d=await authApi.login(user,password);if(epoch!==generation)return;setToken(d.token);apply(d)}
  async function restore(force=false){
    if(!getToken()){permissions.value=[];actionScopes.value={};return}
    if(!force&&username.value)return
    if(!pending){const epoch=generation;pending=authApi.me().then(d=>{if(epoch===generation&&getToken())apply(d)}).catch(e=>{
      if(epoch===generation){if(e instanceof HttpError&&e.code===401){username.value='';role.value='';roles.value=[];roleName.value='';dataScope.value=null;actionScopes.value={};permissions.value=[];loggedIn.value=false;restoreError.value=''}else restoreError.value=(e as Error).message||'暂时无法连接平台'}
      throw e
    }).finally(()=>{if(epoch===generation)pending=null})}
    return pending
  }
  async function logout(){
    const epoch=++generation;pending=null
    try{await authApi.logout()}catch(e){if(!(e instanceof HttpError&&e.code===401))throw e}
    if(epoch!==generation)return
    username.value='';role.value='';roles.value=[];roleName.value='';dataScope.value=null;actionScopes.value={};permissions.value=[];loggedIn.value=false;restoreError.value='';clearToken()
  }
  function can(p:string){return permissions.value.includes(p)}
  function canIn(p:string,namespace:string,business:string,applicationType='unknown'){return can(p)&&(!(p in actionScopes.value)||scopeAllows(actionScopes.value[p],namespace,business,applicationType))}
  function landing(){const pages=['overview','applications','operations','entries','environments','workloads','nodes','network','ingresses','storage','config','nacos','observability','settings','access','search'];return '/'+(pages.find(p=>can('page.'+p))||'forbidden')}
  return {dataScope,actionScopes,restricted,accessKey,username,role,roles,roleName,permissions,loggedIn,restoreError,login,restore,logout,can,canIn,landing}
})
