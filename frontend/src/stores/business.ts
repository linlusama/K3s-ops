import { defineStore } from 'pinia'
import { computed,ref } from 'vue'
import { catalogApi } from '../api/endpoints'
import type { CatalogEntry } from '../api/types'
import { catalogKey,relatedBusiness,resolveBusiness } from '../utils/business'

export const useBusinessStore=defineStore('business',()=>{
  const entries=ref<CatalogEntry[]>([]),error=ref(''),loaded=ref(false)
  let pending:Promise<void>|undefined,lastLoad=0,generation=0
  const index=computed(()=>Object.fromEntries(entries.value.map(e=>[catalogKey(e.namespace,e.kind,e.name),e])))
  function replace(data:CatalogEntry[]){entries.value=data;error.value='';loaded.value=true;lastLoad=Date.now()}
  function load(force=false):Promise<void>{
    if(force){generation++;pending=undefined}
    if(pending)return pending
    if(!force&&Date.now()-lastLoad<30000)return Promise.resolve()
    const current=generation
    pending=catalogApi.list().then(data=>{if(current===generation)replace(data)}).catch(e=>{if(current===generation)error.value='业务归属更新失败，保留上次结果：'+(e as Error).message}).finally(()=>{if(current===generation)pending=undefined})
    return pending
  }
  function group(ns:string,kind:string,name:string){return resolveBusiness(index.value[catalogKey(ns,kind,name)],name)}
  function related(ns:string,name:string,workloads?:string[]){return relatedBusiness(entries.value,ns,workloads?.length?workloads:[name])}
  function reset(){generation++;entries.value=[];error.value='';loaded.value=false;lastLoad=0;pending=undefined}
  return{entries,index,error,loaded,load,replace,group,related,reset}
})
