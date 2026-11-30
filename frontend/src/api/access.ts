import { get, post, put, del } from './http'
export interface AccessUser {id?:string;username:string;displayName:string;role:string;roles?:string[];disabled:boolean}
export interface DataScope {allBusinesses:boolean;businesses:string[];allNamespaces:boolean;namespaces:string[];applicationTypes?:string[];anyOf?:DataScope[];allOf?:DataScope[]}
export interface ScopeOptions {businesses:string[];namespaces:string[];globalPermissions:string[]}
export interface AccessRole {id:string;name:string;permissions:string[];builtin:boolean;scope?:DataScope|null}
export interface Capability {id:string;name:string;pages?:string[]}
export interface AccessData {users:AccessUser[];roles:AccessRole[];capabilities:Capability[];scopeOptions?:ScopeOptions}
const root='/api/v1/access'
export const accessApi={
 list:()=>get<AccessData>(root),
 saveUser:(u:AccessUser,password:string,create:boolean)=>(create?post:put)(root+'/users'+(create?'':'/'+encodeURIComponent(u.username)),{...u,password}),
 deleteUser:(name:string)=>del(root+'/users/'+encodeURIComponent(name)),
 saveRole:(r:AccessRole,create:boolean)=>(create?post:put)(root+'/roles'+(create?'':'/'+encodeURIComponent(r.id)),r),
 deleteRole:(id:string)=>del(root+'/roles/'+encodeURIComponent(id)),
}
