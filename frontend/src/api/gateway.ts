import { get, post } from './http'
export interface GatewayPath {path:string;pathType:'Prefix'|'Exact';service:string;port:string}
export interface GatewaySpec {name:string;business:string;class:string;host:string;tlsSecret:string;paths:GatewayPath[];uid:string;version:string;reason:string}
export interface GatewayRequest {action:'create'|'update'|'delete';spec:GatewaySpec}
export interface GatewayRoute {name:string;business:string;class:string;hosts:string[];rules:{host:string;path:string;backendSvc:string;backendPort:string}[];tls:boolean;addresses:string[];editable:boolean;deletable:boolean;readOnlyReason?:string;jenkinsJob?:string;source:string;spec:GatewaySpec}
export interface GatewayOptions {routes:GatewayRoute[];services:{name:string;business:string;ports:string[];ready:number;total:number}[];classes:string[];tlsSecrets:string[];frozen:boolean;writable:boolean;writeReason:string}
export interface GatewayPlan {fingerprint:string;manifest:string;before:string;warnings:string[];request:GatewayRequest;jenkinsJob?:string}
const base=(ns:string)=>`/api/v1/namespaces/${encodeURIComponent(ns)}`
export const gatewayApi={
  options:(ns:string)=>get<GatewayOptions>(base(ns)+'/gateway-routes'),
  plan:(ns:string,request:GatewayRequest)=>post<GatewayPlan>(base(ns)+'/gateway-route-plans',request),
  change:(ns:string,request:GatewayRequest,fingerprint:string,requestId:string)=>post<{jobId:string}>(base(ns)+'/gateway-route-changes',{...request,fingerprint,requestId}),
}
