import type { ExposedRow, ServiceRow } from '../api/types'
import {resourceTextMatches} from './resourceSearch.ts'

export type EntryCategory = 'frontend' | 'tools' | 'backend' | 'connection'
export interface ResourceEntry {
  aliasFor?: string
  accessType?: 'nodeport' | 'ingress'
  workloads?: string[]
  id: string
  name: string
  namespace: string
  category: EntryCategory
  address: string
  href: string
  protocol: string
  portName: string
  servicePort: number
  nodePort: number
  clusterDNS: string
  note: string
}
export interface ResourceEntryGroup {
  id: string
  name: string
  namespace: string
  category: EntryCategory
  workloads: string[]
  entries: ResourceEntry[]
}

export function safeWebUrl(value:string):string {
  try { const u=new URL(value);return ['http:','https:'].includes(u.protocol)&&!u.username&&!u.password?u.href:'' } catch { return '' }
}

// The Services API already exposes Kubernetes port names. Prefer that evidence
// over numeric conventions, so a custom Dubbo port is still a client connection.
function portDetails(service: Pick<ServiceRow, 'ports'> | undefined, port: number) {
  for (const value of service?.ports || []) {
    const match = value.match(/^\s*(?:(\S+)\s+)?(\d+)(?:→[^/\s]+)?(?:\/(TCP|UDP|SCTP))?\s*$/i)
    if (match && Number(match[2]) === port) return {name: match[1] || '', transport: match[3]?.toUpperCase() || 'TCP'}
  }
  return {name: '', transport: 'TCP'}
}

function clientProtocol(row: ExposedRow, address: string, portName: string, transport: string): string {
  if (row.accessType === 'ingress') return ''
  if (row.protocol) return row.protocol === 'HTTP' || row.protocol === 'HTTPS' ? '' : row.protocol
  const name = portName.toLowerCase()
  if (transport !== 'TCP') return transport
  if (/dubbo/.test(name) || /^dubbo:\/\//i.test(address)) return 'Dubbo'
  if (/triple|\btri\b/.test(name)) return 'Triple / gRPC'
  if (/grpc/.test(name)) return 'gRPC'
  // Port names explicitly describing a web endpoint win over numeric fallbacks.
  if (/^(http|https|web|management|console|metrics)(-|$)/.test(name)) return ''
  if (/redis/.test(name) || /redis/i.test(row.name) && [6379, 26379].includes(row.servicePort)) return row.servicePort === 26379 || /sentinel/.test(name) ? 'Redis Sentinel' : 'Redis'
  const known: Record<number, string> = {3306:'MySQL',5432:'PostgreSQL',6379:'Redis',26379:'Redis Sentinel',9848:'gRPC',9849:'gRPC',27017:'MongoDB',5672:'AMQP',9092:'Kafka'}
  if (known[row.servicePort]) return known[row.servicePort]!
  if (/clickhouse/i.test(row.name) && row.servicePort === 9000) return 'ClickHouse Native'
  if (row.servicePort >= 20800 && row.servicePort < 21000 || /^cui(-|$)/i.test(row.name) && [30880,40880].includes(row.servicePort)) return 'Dubbo'
  if (/^(tcp|rpc|client|native|sentinel)(-|$)/.test(name)) return 'TCP / RPC'
  const scheme = address.match(/^(mysql|redis|rediss|postgres|postgresql|mongodb|amqp|kafka|tcp|grpc):\/\//i)?.[1]
  return scheme ? scheme.toUpperCase() : ''
}

export function resourceEntry(row:ExposedRow,namespace:string,address:string,index=0,service?:Pick<ServiceRow, 'ports'>):ResourceEntry {
  const port = portDetails(service, row.servicePort)
  const protocol = clientProtocol(row, address, port.name, port.transport)
  const client = !!protocol
  let href=client?'':safeWebUrl(address)
  if(href&&!row.protocol&&/nacos/i.test(row.name)&&new URL(href).pathname==='/'){const u=new URL(href);u.pathname='/nacos';href=u.href}
  return {aliasFor:row.aliasFor,accessType:row.accessType,workloads:row.workloads,id:`${row.namespace||namespace}/${row.name}/${row.accessType||'nodeport'}/${row.nodePort}/${address}/${index}`,name:row.name,namespace:row.namespace||namespace,category:row.group==='frontend'?'frontend':row.group==='backend'?'backend':client?'connection':'tools',address:client?address.replace(/^https?:\/\//,'').replace(/\/$/,''):href||address,href,protocol:protocol|| (href.startsWith('https:')?'HTTPS':href?'HTTP':'客户端连接'),portName:port.name,servicePort:row.servicePort,nodePort:row.nodePort,clusterDNS:row.clusterDNS||'',note:row.note||''}
}

export function groupResourceEntries(entries: ResourceEntry[]): ResourceEntryGroup[] {
  const groups = new Map<string, ResourceEntryGroup>()
  const canonical = new Map(entries.map(e => [`${e.namespace}/${e.name}`, e]))
  for (const entry of entries) {
    const owner = entry.aliasFor ? canonical.get(`${entry.namespace}/${entry.aliasFor}`) || entry : entry
    const workloads = [...new Set(owner.workloads || [])].sort()
    const name = workloads.length === 1 ? workloads[0]!.split('/').at(-1)! : owner.aliasFor || owner.name
    // Only merge distinct Services when Kubernetes confirms the same single
    // workload (or an explicit alias). Equal names across namespaces stay apart.
    const key = `${entry.namespace}/${workloads.length === 1 ? workloads[0] : 'Service/'+name}`
    if (!groups.has(key)) groups.set(key, {id:key,name,namespace:entry.namespace,category:entry.category,workloads,entries:[]})
    const group = groups.get(key)!
    if (!group.entries.some(e => e.name === entry.name && e.address === entry.address && e.servicePort === entry.servicePort && e.nodePort === entry.nodePort && e.accessType === entry.accessType)) group.entries.push(entry)
    group.workloads = [...new Set([...group.workloads, ...(entry.workloads || [])])].sort()
    const rank: EntryCategory[] = ['frontend', 'backend', 'tools', 'connection']
    if (rank.indexOf(entry.category) < rank.indexOf(group.category)) group.category = entry.category
  }
  for (const group of groups.values()) group.entries.sort((a,b) => Number(!a.href)-Number(!b.href) || Number(!!a.aliasFor)-Number(!!b.aliasFor) || Number(a.accessType!=='ingress')-Number(b.accessType!=='ingress') || a.servicePort-b.servicePort || a.address.localeCompare(b.address))
  return [...groups.values()].sort((a,b) => a.name.localeCompare(b.name) || a.namespace.localeCompare(b.namespace))
}

export function resourceCategoryMatches(group: ResourceEntryGroup, category: string): boolean {
  return category === 'all' || category === group.category || category === 'connection' && group.entries.some(e => !e.href)
}

export function resourceGroupMatches(group: ResourceEntryGroup, query: string, displayText = ''): boolean {
  return resourceTextMatches(query,[group.name,group.namespace,displayText,...group.entries.flatMap(e => [e.name,e.aliasFor || '',e.address,e.clusterDNS,e.protocol,e.portName,String(e.servicePort),String(e.nodePort || ''),e.nodePort?'NodePort':'',':'+e.servicePort,e.nodePort?':'+e.nodePort:''])])
}
