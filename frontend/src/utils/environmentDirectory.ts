import type {EnvRow,NsRow} from '../api/types'

// Namespace browsing scopes are returned by the shared scope API, but are not
// registered environments and must never be presented as environment cards.
export function registeredEnvironments(rows:EnvRow[]){return rows.filter(e=>e.kind==='business'||e.kind==='system')}
export function namespaceMatches(n:NsRow,query:string){return [n.name,n.displayName,n.owner,n.description].filter(Boolean).join(' ').toLocaleLowerCase().includes(query.trim().toLocaleLowerCase())}
export function namespaceEnvironmentName(n:NsRow,envs:EnvRow[]){return n.environmentId==='unassigned'||n.environmentId.startsWith('namespace:')?'未归属环境':envs.find(e=>e.id===n.environmentId)?.name||n.environmentName||n.environmentId}
