export const configurationSections = [
 {id:'nacos',label:'业务配置',type:'Nacos',description:'应用配置、订阅与发布记录',permission:'page.nacos'},
 {id:'configmap',label:'集群配置',type:'ConfigMap',description:'容器挂载与集群运行参数',permission:'page.config'},
 {id:'secret',label:'凭据',type:'Secret',description:'凭据类型与键名，密钥值受保护',permission:'page.config'},
] as const
export type ConfigurationSection=typeof configurationSections[number]['id']
export function allowedConfigurationSections(permissions:readonly string[]){return configurationSections.filter(s=>permissions.includes(s.permission))}
export function configurationSection(tab:unknown,permissions:readonly string[]):ConfigurationSection|undefined{
 const allowed=allowedConfigurationSections(permissions)
 return allowed.find(s=>s.id===tab)?.id||allowed[0]?.id
}
export function canAccessPage(path:string,permissions:readonly string[]){
 if(path==='/mcp')return true
 if(path==='/namespaces')return permissions.includes('page.environments')
 return path==='/config'||path==='/nacos'?allowedConfigurationSections(permissions).length>0:permissions.includes('page.'+path.slice(1))
}
export function legacyNacosLocation(query:Record<string,unknown>){return {path:'/config',query:{...query,tab:'nacos'}}}
