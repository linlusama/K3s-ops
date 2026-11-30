import {api} from './http'

export interface FrontendBackendWorkload {kind:string;name:string;displayName:string;ready:number;desired:number}
export interface FrontendBackendRow {path:string;match?:string;upstream:string;rewrite?:string;file?:string;line?:number;container:string;source:string;pod?:string;status:'linked'|'external'|'unresolved'|'restricted';requestURLs:string[];target?:{namespace:string;service:string;port:number;workloads:FrontendBackendWorkload[]}}
export interface FrontendBackends {applicable:boolean;namespace:string;kind:string;name:string;uid?:string;rows:FrontendBackendRow[];externalScripts?:string[];warnings:string[];checkedAt?:string}
export interface FrontendApplication {namespace:string;kind:string;name:string;uid?:string;images?:string[]}
export function looksLikeFrontend(name:string,images:string[]=[],labels:Record<string,string>={}){const kind=labels['k3s-ops.io/application-type'];if(kind)return kind==='frontend';return /(?:-fe(?:-|$)|frontend|fe-web|-ui$)/i.test(name)||images.some(image=>/nginx/i.test(image))}
export function frontendBackendInterfaces(target:FrontendApplication,fresh=false,signal?:AbortSignal){
 const q=new URLSearchParams();if(target.uid)q.set('uid',target.uid);if(fresh)q.set('fresh','1')
 const path=`/api/v1/namespaces/${encodeURIComponent(target.namespace)}/applications/${encodeURIComponent(target.kind)}/${encodeURIComponent(target.name)}/backend-interfaces`
 return api<FrontendBackends>(path+'?'+q,{signal}).then(r=>r.data)
}
