import type {CatalogEntry} from '../api/types'
import {resourceIdentity, type ResourceIdentity} from './resourceIdentity.ts'
import {resourceGroupMatches, type ResourceEntry, type ResourceEntryGroup} from './resourceEntries.ts'
import {searchTerms} from './resourceSearch.ts'
export {searchTerms} from './resourceSearch.ts'

export function directoryTarget(group:ResourceEntryGroup):{namespace:string;kind:string;name:string}|null{
 if(group.namespace==='external')return null
 if(group.workloads.length===1){const [kind,name]=group.workloads[0]!.split('/');if(kind&&name&&['deployment','statefulset'].includes(kind.toLowerCase()))return {namespace:group.namespace,kind:kind.toLowerCase(),name}}
 const service=group.entries.find(e=>!e.aliasFor)||group.entries[0]
 return service?{namespace:group.namespace,kind:'service',name:service.aliasFor||service.name}:null
}
export function directoryCatalogEntry(group:ResourceEntryGroup,catalog:CatalogEntry[]):CatalogEntry|undefined{
 const target=directoryTarget(group)
 return target?catalog.find(e=>e.namespace===target.namespace&&e.kind.toLowerCase()===target.kind&&e.name===target.name):undefined
}
export function directoryIdentity(group:ResourceEntryGroup,catalog:CatalogEntry[]):ResourceIdentity{
 const identity=resourceIdentity(group.name),entry=directoryCatalogEntry(group,catalog)
 return {...identity,title:entry?.displayName?.trim()||identity.title,code:entry?.directoryCode||identity.code,purpose:entry?.directoryPurpose||identity.purpose}
}
export function directoryCategory(group:ResourceEntryGroup,catalog:CatalogEntry[]):ResourceEntryGroup['category']{
 const value=directoryCatalogEntry(group,catalog)?.directoryCategory
 return value&&['frontend','backend','tools','connection'].includes(value)?value as ResourceEntryGroup['category']:group.category
}
/** Search all endpoints, including addresses not shown in the compact preview. */
export function directoryScore(group:ResourceEntryGroup,query:string,identity:ResourceIdentity,context=''):number{
 const display=[identity.title,identity.code,identity.purpose,context].join(' ')
 if(!resourceGroupMatches(group,query,display))return -1
 const terms=searchTerms(query),names=[group.name,identity.title,identity.code].map(v=>v.normalize('NFKC').toLowerCase())
 if(!terms.length)return 0
 const full=query.normalize('NFKC').trim().toLowerCase()
 return (names.includes(full)?10000:0)+terms.reduce((score,term)=>score+(names.some(n=>n===term)?1000:names.some(n=>n.startsWith(term))?400:names.some(n=>n.includes(term))?150:group.namespace.toLowerCase()===term?80:10),0)
}
/** Keep web and client access visible together; port searches reveal their matching endpoint. */
export function previewConnections(group:ResourceEntryGroup,query=''):ResourceEntry[]{
 const terms=searchTerms(query)
 const score=(e:ResourceEntry)=>{const fields=[e.address,e.protocol,e.portName,e.clusterDNS,String(e.nodePort||''),String(e.servicePort),':'+e.servicePort].join(' ').normalize('NFKC').toLowerCase();return terms.filter(t=>fields.includes(t)).length}
 const ordered=group.entries.map((entry,index)=>({entry,index,score:score(entry)})).sort((a,b)=>b.score-a.score||a.index-b.index)
 const first=ordered[0]?.entry;if(!first)return []
 const rest=ordered.filter(e=>e.entry.id!==first.id)
 const best=rest.filter(e=>e.score===(rest[0]?.score||0))
 const different=best.find(e=>e.entry.protocol!==first.protocol)||best.find(e=>e.entry.accessType!==first.accessType)||best[0]
 return different?[first,different.entry]:[first]
}
export type DirectoryLayout='cards'|'list'
export function directoryPreferenceKey(username:string):string{return username?'k3sops.directory.v1:'+encodeURIComponent(username):''}
export function directoryPreferences(value:unknown):{layout:DirectoryLayout;favorites:string[]}{
 const data=value&&typeof value==='object'?value as Record<string,unknown>:{}
 return {layout:data.layout==='cards'?'cards':'list',favorites:Array.isArray(data.favorites)?[...new Set(data.favorites.filter((v):v is string=>typeof v==='string'&&v.length>0&&v.length<=600))].slice(0,500):[]}
}
