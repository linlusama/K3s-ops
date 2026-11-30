import {get,put} from './http'
export interface EditableInformation {displayName:string;owner:string;description:string;environmentId?:string}
export interface EnvironmentInformation extends EditableInformation {id:string;kind:string;namespaces?:string[];environmentId:string;assignmentLocked:boolean;environments?:{id:string;name:string;disabled?:boolean}[];revision:string}
const root='/api/v1/clusters/k3s-main'
const path=(kind:'environment'|'namespace',id:string)=>kind==='environment'?root+'/environments/'+encodeURIComponent(id)+'/information':root+'/namespace-information/'+encodeURIComponent(id)
export const environmentInformationApi={read:(kind:'environment'|'namespace',id:string)=>get<EnvironmentInformation>(path(kind,id)),save:(kind:'environment'|'namespace',id:string,info:EditableInformation,revision:string)=>put<{saved:boolean;id:string}>(path(kind,id),{...info,revision})}
export const environmentInformationChanged='k3sops:environment-information-changed'
