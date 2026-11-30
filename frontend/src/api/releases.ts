import { api, get, post } from './http'
import type { ReleaseStatus } from './types'
export interface ReleaseTarget {namespace:string;name:string;container:string;uid:string;resourceVersion:string;image:string;digest:string;configHash:string;replicas:number;ready:boolean}
export interface ReleaseRecord {jenkinsUrl?:string;commit?:string;branch?:string;parameters?:Record<string,string>;id:string;app:string;job:string;executionJob:string;namespace:string;mode:'deploy'|'rollback';actor:string;reason:string;createdAt:string;queueUrl:string;number:number;status:ReleaseStatus;before:ReleaseTarget[];after:ReleaseTarget[];targetDigest?:string;targetLabel?:string;workloadImage?:string}
export interface RollbackVersion {job?:string;digest:string;tags:string[];pushedAt:string;publishedAt?:string;number:number;verified:boolean;current:boolean;available:boolean;configChanged:boolean}
export interface RollbackOptions {supported:boolean;reason?:string;current?:ReleaseTarget;versions?:RollbackVersion[];executionJob?:string;targets:{namespace:string;name:string}[]}
export interface RollbackRequest {requestId:string;job:string;namespace:string;name:string;digest:string;expectedUID:string;expectedVersion:string;reason:string;unverifiedConfirmed:boolean}
const base='/api/v1/clusters/k3s-main/jenkins'
export const releaseApi={
 list:()=>get<ReleaseRecord[]>(base+'/releases'),
 detail:(id:string,signal?:AbortSignal)=>api<ReleaseRecord>(base+'/releases/'+encodeURIComponent(id),{signal}).then(res=>res.data),
 cancel:(id:string)=>post<ReleaseRecord>(base+'/releases/'+encodeURIComponent(id)+'/cancel',{}),
 options:(job:string)=>get<RollbackOptions>(base+'/rollback-options?job='+encodeURIComponent(job)),
 rollback:(request:RollbackRequest)=>post<ReleaseRecord>(base+'/rollback',request),
}
// Works on intranet HTTP, where crypto.randomUUID is unavailable.
let requestSequence=0
export function releaseRequestID(){
 try{const bytes=new Uint32Array(4);globalThis.crypto.getRandomValues(bytes);return 'rel-'+Array.from(bytes,b=>b.toString(16).padStart(8,'0')).join('')}catch{
  // An operation key, never a credential. Supports older intranet browsers.
  return `rel-${Date.now().toString(36)}-${++requestSequence}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`
 }
}
