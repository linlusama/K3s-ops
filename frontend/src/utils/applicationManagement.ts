import type {CatalogEntry} from '../api/types'
import type {ApplicationGroup,ApplicationInstance} from './applicationDirectory'

export const applicationInstanceKey=(i:ApplicationInstance)=>`${i.ns}/${i.wl.kind}/${i.wl.name}`
export function applicationDisplayName(g:ApplicationGroup,index:Record<string,CatalogEntry>):string{
 const names=new Set(g.instances.map(i=>index[applicationInstanceKey(i)]?.displayName||g.name))
 return names.size===1?[...names][0]!:g.name
}
export function applicationMatches(g:ApplicationGroup,index:Record<string,CatalogEntry>,query:string):boolean{
 const text=[g.name,...g.instances.flatMap(i=>[i.wl.name,i.ns,index[applicationInstanceKey(i)]?.displayName||''])].join(' ').toLocaleLowerCase()
 return text.includes(query.trim().toLocaleLowerCase())
}
export const applicationJobFinished=(state:string)=>['succeeded','cancelled','partial'].includes(state)||state.startsWith('failed')
