import {get,post,api} from './http'
import type {JenkinsJob} from './types'
export interface SQLFinding {level:string;code:string;message:string}
export interface SQLAudit {sha256:string;mode:string;risk:string;note:string;findings:SQLFinding[];statements:{number:number;operation:string;tables:string[];findings:SQLFinding[]}[]}
export interface RecordedBuild {number:number;branch:string;actor:string;result:string;building:boolean;timestamp:number;duration:number;url:string;syncedAt:string}
export interface RecordProject {name:string;source:'git'|'image'|'config';branch:string;commit:string;image:string;jenkinsJob:string;buildNumber:number;releaseId:string;build?:RecordedBuild;syncError?:string}
export interface RecordConfig {kind:string;target:string;summary:string;result:string}
export interface RecordSQL {database:string;dialect:string;content:string;rollback:string;execution:string;operator:string;executedAt:string;result:string;audit?:SQLAudit}
export interface ReleaseRecordContent {title:string;business:string;environment:string;deploymentType:'docker'|'kubernetes'|'other';namespace:string;server:string;operator:string;summary:string;rollbackPlan:string;status:string;verification:string;publishedAt:string;projects:RecordProject[];configs:RecordConfig[];sql:RecordSQL[]}
export interface ReleaseDocument extends ReleaseRecordContent {id:string;version:number;createdBy:string;createdAt:string;updatedBy:string;updatedAt:string}
export interface RecordSummary {id:string;version:number;title:string;business:string;environment:string;deploymentType:string;namespace:string;server:string;operator:string;status:string;projects:RecordProject[];configCount:number;sqlCount:number;sqlRisk:string;createdBy:string;createdAt:string;updatedAt:string;publishedAt:string}
const base='/api/v1/release-records'
export const releaseRecordsApi={
 list:(filter:Record<string,string|number>)=>get<{items:RecordSummary[];total:number;page:number;pageSize:number}>(base+'?'+new URLSearchParams(Object.entries(filter).filter(([,v])=>v!=='').map(([k,v])=>[k,String(v)]))),
 get:(id:string)=>get<ReleaseDocument>(base+'/'+encodeURIComponent(id)),
 version:(id:string,version:number)=>get<ReleaseDocument>(base+'/'+encodeURIComponent(id)+'/versions/'+version),
 create:(content:ReleaseRecordContent,requestId:string)=>post<ReleaseDocument>(base,{...content,requestId}),
 update:(id:string,version:number,content:ReleaseRecordContent)=>api<ReleaseDocument>(base+'/'+encodeURIComponent(id),{method:'PUT',body:JSON.stringify({...content,version})}).then(r=>r.data),
 sync:(id:string,version:number)=>post<ReleaseDocument>(base+'/'+encodeURIComponent(id)+'/sync',{version}),
 auditSQL:(content:string,dialect:string)=>post<SQLAudit>(base+'/sql-audit',{content,dialect}),
 jobs:(business:string,ns='')=>get<JenkinsJob[]>(base+'/jobs?'+new URLSearchParams({business,ns})),
 build:(business:string,ns:string,job:string,number:number)=>get<{number:number;parameters:Record<string,string>;actor:string;result:string;building:boolean;timestamp:number;duration:number;url:string}>(base+'/build?'+new URLSearchParams({business,ns,job,number:String(number)})),
}
