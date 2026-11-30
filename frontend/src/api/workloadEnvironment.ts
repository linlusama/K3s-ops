import {get, post} from './http'
import type {Job} from './types'

export type EnvironmentChangeProgress=Pick<Job,'id'|'state'|'stages'|'result'>&{canStopWaiting:boolean;configurationApplied?:boolean;instancesReady?:boolean}

export interface EnvironmentVariable {
 name:string;source:'value'|'configmap'|'secret'|'field'|'runtime';value?:string;resource?:string;key?:string;
 inherited:boolean;masked:boolean;generated?:boolean;persisted?:boolean
}
export interface EnvironmentContainer {name:string;image:string;variables:EnvironmentVariable[];sources:string[]}
export interface WorkloadEnvironment {
 namespace:string;kind:string;name:string;uid:string;revision:string;environmentRevision:string;business:string;editable:boolean;reason?:string;
 managed:boolean;job?:string;replicas:number;strategy:string;containers:EnvironmentContainer[];warnings:string[];activeChange?:EnvironmentChangeProgress
 persistence?:'pipeline'|'workload';overrideCount?:number
}
export interface EnvironmentChange {container:string;name:string;delete?:boolean;source?:'value'|'configmap'|'secret'|'sensitive';value?:string;resource?:string;key?:string}
export interface EnvironmentInput {revision:string;environmentRevision:string;action:'save-restart'|'restart';changes:EnvironmentChange[];reason:string;requestId:string;fingerprint?:string}
export interface EnvironmentPlan {
 fingerprint:string;namespace:string;kind:string;name:string;action:'save-restart'|'restart';managed:boolean;job?:string;replicas:number;
 differences:{container:string;name:string;before:string;after:string}[];warnings:string[]
}
export interface EnvironmentTarget {namespace:string;kind:string;name:string}
const root=(target:EnvironmentTarget)=>`/api/v1/namespaces/${encodeURIComponent(target.namespace)}/workloads/${encodeURIComponent(target.kind)}/${encodeURIComponent(target.name)}`
export const workloadEnvironmentApi={
 read:(target:EnvironmentTarget)=>get<WorkloadEnvironment>(root(target)+'/environment'),
 plan:(target:EnvironmentTarget,body:EnvironmentInput)=>post<EnvironmentPlan>(root(target)+'/environment-plans',body),
 submit:(target:EnvironmentTarget,body:EnvironmentInput)=>post<{jobId:string}>(root(target)+'/environment-changes',body),
 progress:(target:EnvironmentTarget,id:string)=>get<EnvironmentChangeProgress>(root(target)+'/environment-changes/'+encodeURIComponent(id)),
 stopWaiting:(target:EnvironmentTarget,id:string)=>post<EnvironmentChangeProgress>(root(target)+'/environment-changes/'+encodeURIComponent(id)+'/stop-waiting',{})
}
