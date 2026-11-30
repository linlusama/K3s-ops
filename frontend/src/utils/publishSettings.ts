import type {PublishSettings} from '../api/appdeploy'
import {buildTemplates} from './applicationBuild.ts'
export {buildTemplates}
export const publishActions=[{value:'BUILD_AND_DEPLOY',label:'从 Git 构建并发布'},{value:'BUILD_IMAGE_ONLY',label:'仅构建并推送镜像'},{value:'DEPLOY_EXISTING_IMAGE',label:'发布已有镜像'}]
export const accessModes=[{value:'internal',label:'仅集群内'},{value:'nodeport',label:'NodePort'},{value:'ingress',label:'Ingress'},{value:'both',label:'Ingress + NodePort'}]
export function publishSettingsDraft(settings:PublishSettings):PublishSettings{return JSON.parse(JSON.stringify(settings))}
export function normalizePublishAccess(settings:PublishSettings):PublishSettings{
 const draft=publishSettingsDraft(settings)
 if(draft.exposure!=='internal')draft.service=true
 if(!['ingress','both'].includes(draft.exposure)){draft.ingressHost='';draft.ingressPath='';draft.ingressClass='';draft.tlsSecret=''}
 if(draft.runtime){if(draft.runtime.readinessMode!=='http')draft.runtime.readinessPath='';for(const env of draft.runtime.env){if(env.source==='value'){env.resource='';env.key=''}else env.value=''}}
 return draft
}
export function publishSettingChanges(before:PublishSettings,after:PublishSettings):{label:string;before:string;after:string}[]{
 const names:Partial<Record<keyof PublishSettings,string>>={gitUrl:'Git 仓库',gitBranch:'代码分支',buildTemplate:'构建方式',buildContext:'构建目录',dockerfile:'Dockerfile 路径',artifactPath:'Jar 产物路径',action:'默认作业方式',image:'默认镜像',service:'创建 Service',exposure:'访问方式',ingressHost:'Ingress 域名',ingressPath:'Ingress 路径',ingressClass:'入口控制器',tlsSecret:'TLS 证书'}
 const labels=[...buildTemplates,...publishActions,...accessModes,{value:'none',label:'不启用探测'},{value:'http',label:'HTTP 探测'},{value:'tcp',label:'TCP 探测'},{value:'exec',label:'命令探测'},{value:'grpc',label:'gRPC 探测'}]
 const display=(value:unknown)=>typeof value==='boolean'?(value?'开启':'关闭'):labels.find(v=>v.value===value)?.label||(value===0?'0':String(value||'未设置'))
 const changes=(Object.keys(names) as (keyof PublishSettings)[]).filter(k=>before[k]!==after[k]).map(k=>({label:names[k]!,before:display(before[k]),after:display(after[k])}))
 const runtimeNames={replicas:'副本数量',port:'容器端口',cpuRequest:'CPU 申请',cpuLimit:'CPU 上限',memoryRequest:'内存申请',memoryLimit:'内存上限',readinessMode:'就绪探测',readinessPath:'探测路径',storageSize:'持久化容量',storageClass:'存储类型'}
 if(before.runtime&&after.runtime){for(const key of Object.keys(runtimeNames) as (keyof typeof runtimeNames)[]){if(before.runtime[key]!==after.runtime[key])changes.push({label:runtimeNames[key],before:display(before.runtime[key]),after:display(after.runtime[key])})}
 if(JSON.stringify(before.runtime.imagePullSecrets)!==JSON.stringify(after.runtime.imagePullSecrets))changes.push({label:'镜像拉取凭据',before:before.runtime.imagePullSecrets.join('、')||'未设置',after:after.runtime.imagePullSecrets.join('、')||'未设置'})
 const envText=(env:typeof after.runtime.env[number]|undefined)=>!env?'未设置':env.source==='value'?'直接填写（值已隐藏）':(env.source==='secret'?'Secret':'ConfigMap')+'/'+env.resource+'#'+env.key
 const keys=new Set([...before.runtime.env,...after.runtime.env].map(e=>e.name));for(const name of keys){const a=before.runtime.env.find(e=>e.name===name),b=after.runtime.env.find(e=>e.name===name);if(JSON.stringify(a)!==JSON.stringify(b))changes.push({label:'环境变量 '+name,before:envText(a),after:b?envText(b):'已删除'})}}
 if(before.frontend&&after.frontend){const fields={nodeVersion:'Node 版本',packageManager:'包管理器',installCommand:'依赖安装命令',buildCommand:'前端构建命令',outputDir:'静态产物目录',nginxConfig:'Nginx 配置路径'};for(const key of Object.keys(fields) as (keyof typeof fields)[]){if(before.frontend[key]!==after.frontend[key])changes.push({label:fields[key],before:display(before.frontend[key]),after:display(after.frontend[key])})}}
 return changes
}
