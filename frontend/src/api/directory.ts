import {get,put} from './http'
export interface DirectoryTarget{namespace:string;kind:string;name:string}
export interface DirectoryInput{displayName:string;code:string;category:string;purpose:string;business:string}
export interface DirectoryInformation extends Omit<DirectoryInput,'business'>,DirectoryTarget{business:string;explicitBusiness:string;automaticBusiness:string;groups:string[];revision:string}
const path=(target:DirectoryTarget)=>`/api/v1/namespaces/${encodeURIComponent(target.namespace)}/directory/${encodeURIComponent(target.kind)}/${encodeURIComponent(target.name)}`
export const directoryApi={read:(target:DirectoryTarget)=>get<DirectoryInformation>(path(target)),save:(target:DirectoryTarget,data:DirectoryInput&{revision:string})=>put<DirectoryInformation>(path(target),data)}
