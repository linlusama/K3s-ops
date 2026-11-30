import {get,post} from './http'
export type ApplicationType='frontend'|'backend'
export interface FrontendBuildSettings {nodeVersion:string;packageManager:'npm'|'yarn'|'pnpm';installCommand:string;buildCommand:string;outputDir:string;nginxConfig:string}
export type BuildTemplate='dockerfile'|'maven8'|'maven17'|'maven21'|'node'
export interface DeploymentEnv {name:string;source:'value'|'configmap'|'secret';value:string;resource:string;key:string}
export interface DeploymentEndpoint {kind:'internal'|'nodeport'|'ingress';address:string;note:string;pending?:boolean}
export interface DeploymentSpec {name:string;applicationType?:ApplicationType;frontend?:FrontendBuildSettings;business:string;environment:string;namespace:string;kind:'deployment'|'statefulset';image:string;source:'git'|'image';gitUrl:string;gitBranch:string;buildTemplate:BuildTemplate;buildContext:string;dockerfile:string;artifactPath:string;replicas:number;port:number;service:boolean;exposure:'internal'|'nodeport'|'ingress'|'both';ingressHost:string;ingressPath:string;ingressClass:string;tlsSecret:string;cpuRequest:string;cpuLimit:string;memoryRequest:string;memoryLimit:string;env:DeploymentEnv[];imagePullSecret:string;storageGi:number;storageClass:string;readinessPath:string;reason:string;nacos?:NacosBinding;nacosDisabled?:boolean}
export interface DeploymentBuildProfile {business:string;gitPrefixes:string[];registryPrefix:string;namespaces:string[];imagePullSecret?:string}
export interface NacosConfigRef {dataId:string;group:string}
export interface NacosBinding {profile:string;mode:'spring-import'|'spring-bootstrap';fileExtension?:'yaml'|'properties';config:boolean;discovery:boolean;serviceName:string;configs:NacosConfigRef[]}
export interface DeploymentNacosProfile {id:string;business:string;namespace:string;instance:string;serverAddr:string;tenant:string;group:string;discoveryGroup?:string;metadataGroup?:string;metadataType?:string;configGroups:string[];defaultConfigGroup?:string}
export function nacosConfigDraft(profile?: DeploymentNacosProfile): NacosConfigRef {
  const preferred = profile?.defaultConfigGroup
  const group = preferred && profile?.configGroups.includes(preferred) ? preferred : profile?.group ?? ''
  return { dataId: '', group }
}
export function defaultNacosBinding(profile: DeploymentNacosProfile, serviceName: string): NacosBinding {
  return { profile: profile.id, mode: 'spring-import', fileExtension: 'yaml', config: true, discovery: true, serviceName, configs: [nacosConfigDraft(profile)] }
}
export interface DeploymentDatabasePreset {jdbcPrefix:string;username:string;passwordSecret:string;passwordKey:string}
export interface DeploymentEnvironmentRequirements {required:string[];databasePreset?:DeploymentDatabasePreset|null}
export interface DeploymentNacosPlan {binding:NacosBinding;target:{instance:string;serverAddr:string;tenant:string;group:string;discoveryGroup?:string;metadataGroup?:string;metadataType?:string;secret:string;configHashes:Record<string,string>}}
export interface DeploymentOptions {environmentDefaults?:Record<string,DeploymentEnv[]>;nacosProfiles?:DeploymentNacosProfile[];buildProfiles:DeploymentBuildProfile[];namespaces:{name:string;environment:string;frozen:boolean;deployable:boolean}[];environments:{id:string;name:string;kind?:string}[];businesses:string[];storageClasses:string[];jenkinsEnabled:boolean;jobFolder:string;ingressClasses:{name:string;default:boolean}[];ingressError?:string}
export interface DeploymentPlan {environmentDefaults?:DeploymentEnv[];fingerprint:string;job:string;jenkinsView?:string;manifest:string;jenkinsfile:string;warnings:string[];allowed:boolean;blockers:string[];spec:DeploymentSpec;endpoints:DeploymentEndpoint[];imageRepository?:string;nacos?:DeploymentNacosPlan}
export interface ApplicationRecord {applicationType?:'frontend'|'backend'|'unknown';type?:'application-create'|'application-config';namespace:string;environment:string;kind:'deployment'|'statefulset';name:string;business:string;jobId:string;jenkinsJob?:string;state:string;publish:boolean;result?:string;image?:string;createdAt:string;updatedAt:string;verifiedDeployment?:{releaseId:string;image:string;verifiedAt:string}}
export interface ApplicationConfiguration {namespace:string;kind:string;name:string;business:string;job:string;editable:boolean;reason?:string;runtimeExists:boolean;runtimeReady:boolean;pending:boolean;desired?:DeploymentNacosPlan;runtime?:DeploymentNacosPlan;profiles:DeploymentNacosProfile[];port:number;replicas:number;image:string}
export interface ApplicationConfigurationPlan {fingerprint:string;before?:DeploymentNacosPlan;after?:DeploymentNacosPlan;job:string;publish:boolean;image:string;replicas:number;port:number;warnings:string[]}
const configurationRoot=(ns:string,kind:string,name:string)=>`/api/v1/namespaces/${encodeURIComponent(ns)}/applications/${encodeURIComponent(kind)}/${encodeURIComponent(name)}`
export interface PublishRuntimeSettings {replicas:number;port:number;cpuRequest:string;cpuLimit:string;memoryRequest:string;memoryLimit:string;env:DeploymentEnv[];imagePullSecrets:string[];readinessMode:'none'|'http'|'tcp'|'exec'|'grpc';readinessPath:string;storageSize:string;storageClass:string}
export interface PublishSettings {applicationType?:ApplicationType;frontend?:FrontendBuildSettings;source:'git'|'image';gitUrl:string;gitBranch:string;buildTemplate:BuildTemplate;buildContext:string;dockerfile:string;artifactPath:string;action:'BUILD_AND_DEPLOY'|'BUILD_IMAGE_ONLY'|'DEPLOY_EXISTING_IMAGE';image:string;service:boolean;exposure:'internal'|'nodeport'|'ingress'|'both';ingressHost:string;ingressPath:string;ingressClass:string;tlsSecret:string;runtime?:PublishRuntimeSettings}
export interface ApplicationPublishConfiguration {namespace:string;kind:string;name:string;business:string;job:string;editable:boolean;reason?:string;runtimeExists:boolean;port:number;settings:PublishSettings;ingressClasses:string[];tlsSecrets:string[];storageClasses:string[];envValuesReadable:boolean;runtimePending:boolean}
export interface ApplicationPublishPlan {fingerprint:string;before:PublishSettings;after:PublishSettings;job:string;networkChanged:boolean;applyNetwork:boolean;runtimeChanged:boolean;changes:string[];warnings:string[]}
export const applicationPublishApi={
 read:(ns:string,kind:string,name:string)=>get<ApplicationPublishConfiguration>(configurationRoot(ns,kind,name)+'/publish-configuration'),
 plan:(ns:string,kind:string,name:string,settings:PublishSettings,reason:string)=>post<ApplicationPublishPlan>(configurationRoot(ns,kind,name)+'/publish-configuration-plans',{settings,reason}),
 submit:(ns:string,kind:string,name:string,settings:PublishSettings,reason:string,fingerprint:string,requestId:string)=>post<{jobId:string}>(configurationRoot(ns,kind,name)+'/publish-configuration-changes',{settings,reason,fingerprint,requestId})
}
export const applicationConfigApi={
 read:(ns:string,kind:string,name:string)=>get<ApplicationConfiguration>(configurationRoot(ns,kind,name)+'/configuration'),
 plan:(ns:string,kind:string,name:string,binding:NacosBinding|undefined,reason:string)=>post<ApplicationConfigurationPlan>(configurationRoot(ns,kind,name)+'/configuration-plans',{binding:binding??null,reason}),
 submit:(ns:string,kind:string,name:string,binding:NacosBinding|undefined,reason:string,fingerprint:string,requestId:string)=>post<{jobId:string}>(configurationRoot(ns,kind,name)+'/configuration-changes',{binding:binding??null,reason,fingerprint,requestId})
}
const root='/api/v1/clusters/k3s-main/application-deployments'
export const appdeployApi={
 records:()=>get<ApplicationRecord[]>(root),
 options:()=>get<DeploymentOptions>(root+'/options'),
 environmentRequirements:(target:Pick<DeploymentSpec,'namespace'|'business'>&{nacos:Pick<NacosBinding,'profile'|'config'|'configs'|'fileExtension'>})=>post<DeploymentEnvironmentRequirements>(root+'/environment-requirements',target),
 plan:(s:DeploymentSpec)=>post<DeploymentPlan>(root+'/plans',s),
 submit:(spec:DeploymentSpec,fingerprint:string,requestId:string,publish:boolean)=>post<{jobId:string;job:string}>(root,{spec,fingerprint,requestId,publish})
}
