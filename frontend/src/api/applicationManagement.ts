import {get,post,put} from './http'

export interface ApplicationIdentity {namespace:string;kind:string;name:string;displayName:string;business:string;revision:string;runtimeExists:boolean;jenkinsJob?:string}
export interface RemovalResource {kind:string;name:string;action:'delete'|'retain';reason?:string;uid:string}
export interface ApplicationRemovalPlan {identity:ApplicationIdentity;resources:RemovalResource[];pipeline?:{job:string;action:'delete'|'retain'|'absent';reason:string};preserved:string[];warnings:string[];fingerprint:string;reason:string}
export interface ApplicationMigrationInput {newName:string;displayName:string;keepAliases:boolean;reason:string}
export interface ApplicationMigrationPlan extends ApplicationMigrationInput {identity:ApplicationIdentity;fingerprint:string;changes:{kind:string;before:string;after:string;action:string}[];warnings:string[]}
export interface ApplicationTarget {namespace:string;kind:string;name:string}
export interface ApplicationBusiness {namespace:string;kind:string;name:string;business:string;explicitBusiness:string;revision:string;groups:string[]}
const path=(t:ApplicationTarget)=>`/api/v1/namespaces/${encodeURIComponent(t.namespace)}/applications/${encodeURIComponent(t.kind)}/${encodeURIComponent(t.name)}`
export const applicationManagementApi={
	 business:(t:ApplicationTarget)=>get<ApplicationBusiness>(path(t)+'/business-group'),
	 setBusiness:(t:ApplicationTarget,business:string,revision:string)=>put<ApplicationBusiness>(path(t)+'/business-group',{business,revision}),
 migrationPlan:(t:ApplicationTarget,input:ApplicationMigrationInput)=>post<ApplicationMigrationPlan>(path(t)+'/migration-plans',input),
 migrate:(t:ApplicationTarget,input:ApplicationMigrationInput&{fingerprint:string;requestId:string;confirmation:string})=>post<{jobId:string}>(path(t)+'/migrations',input),
 identity:(t:ApplicationTarget)=>get<ApplicationIdentity>(path(t)+'/identity'),
 rename:(t:ApplicationTarget,displayName:string,revision:string)=>put<ApplicationIdentity>(path(t)+'/identity',{displayName,revision}),
 plan:(t:ApplicationTarget,reason:string)=>post<ApplicationRemovalPlan>(path(t)+'/deletion-plans',{reason}),
 remove:(t:ApplicationTarget,request:{reason:string;fingerprint:string;requestId:string;confirmation:string})=>post<{jobId:string}>(path(t)+'/deletions',request),
}
