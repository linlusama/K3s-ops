import {api, get, post} from './http'
export interface ApplicationFileTarget {namespace:string;kind:string;name:string}
export type ApplicationFileSource='config'|'runtime'|'template'
export interface ApplicationFile {id:string;name:string;source:ApplicationFileSource;kind:string;resource:string;key?:string;language:string;usages:string[];available:boolean;reason?:string}
export interface ApplicationFileIndex extends ApplicationFileTarget {uid:string;source:ApplicationFileSource;readAt:string;files:ApplicationFile[];warnings:string[]}
export interface ApplicationFileContent {id:string;name:string;language:string;content:string;redacted:boolean;truncated:boolean;readAt:string;notice:string}
/** 明文复制用途：copy 复制到剪贴板、download 下载文件、prefetch 打开文件时预取（保证点击复制时在用户手势内同步写剪贴板）。 */
export type ApplicationFileRevealPurpose = 'copy' | 'download' | 'prefetch'
export interface ApplicationFileReveal {namespace:string;kind:string;resource:string;key:string;value:string;encoding:'utf-8'|'base64';readAt:string}
const workloadPath=(t:ApplicationFileTarget)=>`/api/v1/namespaces/${encodeURIComponent(t.namespace)}/workloads/${encodeURIComponent(t.kind)}/${encodeURIComponent(t.name)}`
export interface KubeconfigReference {
  container: string
  source: 'environment'|'argument'|'volume'|'secret-key'|'configmap-key'|'secret-volume'|'configmap-volume'
  resource?: string
  key?: string
  paths?: string[]
}
export interface ApplicationKubernetesAccess extends ApplicationFileTarget {
  clusterId: string
  serviceAccount: string
  automount: boolean | null
  automountSource: 'workload'|'serviceAccount'|'default'|'unavailable'
  kubeconfig: KubeconfigReference[]
}
export const applicationFilesApi={
 list:(t:ApplicationFileTarget,source:ApplicationFileSource)=>get<ApplicationFileIndex>(`${workloadPath(t)}/files?source=${source}`),
 read:(t:ApplicationFileTarget,source:ApplicationFileSource,id:string)=>get<ApplicationFileContent>(`${workloadPath(t)}/files/${encodeURIComponent(id)}?source=${source}`),
 reveal:(t:ApplicationFileTarget,source:ApplicationFileSource,id:string,purpose:ApplicationFileRevealPurpose='copy')=>post<ApplicationFileReveal>(`${workloadPath(t)}/files/${encodeURIComponent(id)}/reveal?source=${source}`,{purpose}),
 kubernetesAccess:(t:ApplicationFileTarget,signal:AbortSignal)=>api<ApplicationKubernetesAccess>(`${workloadPath(t)}/kubernetes-access`,{signal}).then(result=>result.data),
}
