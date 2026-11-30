import {get} from './http'
import type {AuditEntry} from './types'
export interface AuditQuery {page:number;pageSize:number;event:string;q?:string;actor?:string;category?:string;result?:string;namespace?:string;business?:string;environment?:string;start?:string;end?:string}
export interface AuditPage {entries:AuditEntry[];total:number;page:number;pageSize:number;asOf:string}
export const auditApi={query:(filter:AuditQuery)=>{const params=new URLSearchParams();for(const [key,value] of Object.entries(filter))if(value!==undefined&&value!=='')params.set(key,String(value));return get<AuditPage>('/api/v1/audit?'+params)}}
