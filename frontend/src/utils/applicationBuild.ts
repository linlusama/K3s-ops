import type {ApplicationType,DeploymentSpec,FrontendBuildSettings,PublishSettings} from '../api/appdeploy'

export const applicationTypes=[
 {value:'frontend' as const,label:'前端应用',description:'网站、管理后台、H5；编译静态资源或使用仓库 Dockerfile',icon:'overview'},
 {value:'backend' as const,label:'后端服务',description:'API、网关与常驻服务；Maven 或仓库 Dockerfile',icon:'box'}
]
export const frontendDefaults=():FrontendBuildSettings=>({nodeVersion:'22',packageManager:'npm',installCommand:'',buildCommand:'npm run build',outputDir:'dist',nginxConfig:''})
export const buildTemplates=[
 {value:'node',label:'Node · 静态站点',description:'安装依赖、执行自定义命令，产物使用 Nginx 运行'},
 {value:'dockerfile',label:'仓库 Dockerfile',description:'适用于 SSR、其他语言或自定义构建流程'},
 {value:'maven21',label:'Java / Maven · JDK 21',description:'自动打包 Jar 并生成运行镜像'},
 {value:'maven17',label:'Java / Maven · JDK 17',description:'使用 JDK 17 构建'},
 {value:'maven8',label:'Java / Maven · JDK 8',description:'适配现有 Java 8 服务'}
]
export function appType(settings:Pick<DeploymentSpec,'applicationType'|'buildTemplate'|'name'>|PublishSettings):ApplicationType {
 if(settings.applicationType)return settings.applicationType
 if(settings.buildTemplate==='node')return 'frontend'
 if(settings.buildTemplate?.startsWith('maven'))return 'backend'
 const name='name' in settings?settings.name:''
 return /-fe|frontend|-h5$|-web$/.test(name)?'frontend':'backend'
}
export function templatesFor(type:ApplicationType){return buildTemplates.filter(t=>t.value==='dockerfile'||(type==='frontend'?t.value==='node':t.value.startsWith('maven')))}
export function packageBuildCommand(manager:string){return manager==='pnpm'?'corepack pnpm build':manager==='yarn'?'corepack yarn build':'npm run build'}

export function applicationTypeDraft(form:DeploymentSpec,type:ApplicationType):DeploymentSpec {
 const next=JSON.parse(JSON.stringify(form)) as DeploymentSpec
 next.applicationType=type
 if(type==='frontend'){
  next.frontend=next.frontend||frontendDefaults()
  next.buildTemplate='node'
  if(next.port===8080)next.port=80
  if(!next.readinessPath)next.readinessPath='/'
  delete next.nacos
  next.artifactPath=''
 }else{
  delete next.frontend
  next.buildTemplate='dockerfile'
  if(next.port===80)next.port=8080
  if(next.readinessPath==='/')next.readinessPath=''
 }
 return next
}
