import type {AccessUser,AccessRole,DataScope} from '../api/access'

export function userRoleIds(user:Pick<AccessUser,'role'|'roles'>):string[] {
 const ids=Array.isArray(user.roles)?user.roles:user.role?[user.role]:[]
 return [...new Set(ids)].sort((a,b)=>a==='admin'?-1:b==='admin'?1:a<b?-1:a>b?1:0)
}
export function sameRoleSet(left:readonly string[],right:readonly string[]):boolean {
 return JSON.stringify([...new Set(left)].sort())===JSON.stringify([...new Set(right)].sort())
}
export function accountMatches(user:AccessUser,roles:AccessRole[],query:string):boolean {
 const ids=userRoleIds(user),fields=[user.username,user.displayName,...ids,...roles.filter(r=>ids.includes(r.id)).map(r=>r.name)].join(' ').normalize('NFKC').toLowerCase()
 return query.normalize('NFKC').trim().toLowerCase().split(/\s+/).filter(Boolean).every(term=>fields.includes(term))
}
export function scopeRestricted(scope:DataScope|null|undefined):boolean {
 if(!scope)return false
 if(scope.anyOf?.length)return scope.anyOf.every(scopeRestricted)
 if(scope.allOf?.length)return scope.allOf.some(scopeRestricted)
 return !scope.allBusinesses||!scope.allNamespaces||!!scope.applicationTypes?.length
}
export function applicationScopeText(scope:DataScope|null|undefined):string{return scope?.applicationTypes?.length?scope.applicationTypes.map(t=>t==='frontend'?'前端应用':t==='backend'?'后端应用':'未确认类型').join('、'):'全部应用类型'}
export function scopeAllows(scope:DataScope|null|undefined,namespace:string,business:string,applicationType=''):boolean {
 if(!scope)return true
 if(scope.anyOf?.length)return scope.anyOf.some(s=>scopeAllows(s,namespace,business,applicationType))
 if(scope.allOf?.length)return scope.allOf.every(s=>scopeAllows(s,namespace,business,applicationType))
 return (scope.allNamespaces||scope.namespaces.includes(namespace))&&(scope.allBusinesses||scope.businesses.includes(business))&&(!scope.applicationTypes?.length||!!applicationType&&scope.applicationTypes.includes(applicationType))
}
