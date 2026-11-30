import type {IngressRow, ServiceRow} from '../api/types'

export function normalizedSearch(value:string):string {
 return value.normalize('NFKC').trim().toLowerCase()
}

/** Treat pasted web/client URLs as endpoint queries, without making a request. */
export function searchTerms(value:string):string[] {
 return [...new Set(normalizedSearch(value).split(/\s+/).filter(Boolean).map(term=>{
  if(term.includes('://'))try{const url=new URL(term);if(url.host)return url.host}catch{/* Keep an incomplete URL searchable while typing. */}
  return term.replace(/\/$/,'')
 }))]
}

export function resourceTextMatches(query:string,fields:(string|number|undefined)[]):boolean {
 const haystack=normalizedSearch(fields.filter(v=>v!==undefined).join(' '))
 return searchTerms(query).every(term=>haystack.includes(term))
}

function endpointTerm(term:string):{host:string;port:number}|null {
 const match=term.split('/')[0]!.match(/^(\[[^\]]+\]|[^:]*):(\d+)$/)
 if(!match)return null
 const port=Number(match[2]);if(port<1||port>65535)return null
 return {host:match[1]!.replace(/^\[|\]$/g,'').replace(/\.$/,''),port}
}

export function serviceSearchMatches(service:ServiceRow,namespace:string,query:string,context=''):boolean {
 const hosts=[service.name,`${service.name}.${namespace}`,`${service.name}.${namespace}.svc`,`${service.name}.${namespace}.svc.cluster.local`,service.clusterIP,...(service.externalIPs||[])].map(v=>normalizedSearch(v).replace(/\.$/,''))
 const ports=service.portDetails||[]
 const fields=[service.name,service.aliasFor,namespace,service.type,context,...hosts,...(service.workloads||[]),...(service.ports||[]),...ports.flatMap(p=>[p.name,p.port,p.targetPort,p.nodePort||undefined,p.nodePort?'NodePort':'',p.protocol||'TCP'])]
 return searchTerms(query).every(term=>{
  const endpoint=endpointTerm(term)
  if(!endpoint)return resourceTextMatches(term,fields)
  return ports.some(p=>endpoint.host===''?[p.port,p.targetPort,p.nodePort].some(port=>Number(port)===endpoint.port):p.nodePort===endpoint.port&&(service.nodeAddresses||[]).some(host=>normalizedSearch(host).replace(/\.$/,'')===endpoint.host)||p.port===endpoint.port&&hosts.includes(endpoint.host))
 })
}

export function ingressSearchMatches(ingress:IngressRow,namespace:string,query:string,context=''):boolean {
 return resourceTextMatches(query,[ingress.name,namespace,context,...ingress.hosts,...ingress.rules.flatMap(r=>[r.host,r.host+r.path,r.path,r.backendSvc,r.backendPort])])
}
