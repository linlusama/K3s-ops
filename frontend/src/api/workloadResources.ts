import {get,post} from './http'
import type {EnvironmentTarget,EnvironmentPlan} from './workloadEnvironment'
export interface ContainerResources {container:string;cpuRequest:string;cpuLimit:string;memoryRequest:string;memoryLimit:string}
export interface WorkloadResources {namespace:string;kind:string;name:string;revision:string;business:string;replicas:number;editable:boolean;reason?:string;syncWarning?:string;managed:boolean;job?:string;containers:ContainerResources[];pending:ContainerResources[]}
export interface ResourceInput {revision:string;resources:ContainerResources[];reason:string;requestId:string;fingerprint?:string}
export type ResourcePlan=Omit<EnvironmentPlan,'action'> & {action:'resources'}
const root=(t:EnvironmentTarget)=>`/api/v1/namespaces/${encodeURIComponent(t.namespace)}/workloads/${encodeURIComponent(t.kind)}/${encodeURIComponent(t.name)}`
export const workloadResourcesApi={
 read:(t:EnvironmentTarget)=>get<WorkloadResources>(root(t)+'/resources'),
 plan:(t:EnvironmentTarget,input:ResourceInput)=>post<ResourcePlan>(root(t)+'/resource-plans',input),
 submit:(t:EnvironmentTarget,input:ResourceInput)=>post<{jobId:string}>(root(t)+'/resource-changes',input)
}
