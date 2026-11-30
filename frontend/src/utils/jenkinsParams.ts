import type { JenkinsParam } from '../api/types'
/** Jenkins may include a plain string stub and a full definition for the same name. */
export function normalizeJenkinsParams(params:JenkinsParam[]|null|undefined):JenkinsParam[]{
  const unique=new Map<string,JenkinsParam>()
  const score=(p:JenkinsParam)=>(p.type?.includes('Password')?100:0)+(p.choices?.length?20:0)+(p.type&&!p.type.includes('String')?10:0)+(p.description?2:0)
  for(const raw of params||[]){
    if(!raw?.name)continue
    const p={...raw,type:raw.type||'StringParameterDefinition',defaultValue:raw.defaultValue??'',choices:raw.choices?[...new Set(raw.choices)]:undefined}
    const previous=unique.get(p.name)
    const best=!previous||score(p)>=score(previous)?p:previous
    const other=best===p?previous:p
    unique.set(p.name,{...best,description:best.description||other?.description,defaultValue:best.type.includes('Password')?'':best.defaultValue})
  }
  return [...unique.values()]
}
export function initialJenkinsValues(params:JenkinsParam[],environment='',lastValues:Record<string,string>={}):Record<string,string>{
  return Object.fromEntries(params.map(p=>{
    let value=p.choices?.length?(p.choices.includes(p.defaultValue)?p.defaultValue:p.choices[0]!):(p.defaultValue || (p.type.includes('Boolean')?'false':''))
    if(['TEST_ENV','TARGET_ENV'].includes(p.name)&&p.choices?.includes(environment))value=environment
    const previous=lastValues[p.name];if(['GIT_BRANCH','BRANCH','SECONDARY_BRANCH','FRONTEND_NODE_VERSION'].includes(p.name)&&!p.type.includes('Password')&&previous&&(!p.choices?.length||p.choices.includes(previous)))value=previous
    return [p.name,value]
  }))
}
export function jenkinsSubmission(params:JenkinsParam[],values:Record<string,string>):Record<string,string>{
  return Object.fromEntries(params.filter(p=>!(values.mode==='rollback'&&p.name==='BRANCH')).map(p=>[p.name,values[p.name]??'']))
}
/** Keep the form focused on the selected action without changing the server contract. */
export function visibleJenkinsParameters(params:JenkinsParam[],values:Record<string,string>):JenkinsParam[]{
 const action=values.ACTION||''
 return params.filter(p=>{
  if(['CREATE_ONLY','CHECK_ONLY','RELEASE_ID'].includes(p.name))return false
  if(['mode','TEST_ENV','TARGET_ENV'].includes(p.name)&&p.choices?.length===1)return false
  if(p.name==='FRONTEND_NODE_VERSION')return values.mode!=='rollback'&&(!action||action.startsWith('BUILD_'))
  if(!action)return true
  if(['IMAGE_REFERENCE','IMAGE_VERSION'].includes(p.name))return action==='DEPLOY_EXISTING_IMAGE'
  if(p.name==='BASELINE_VERSION')return action.startsWith('REPACKAGE_')
  if(['GIT_BRANCH','SECONDARY_BRANCH'].includes(p.name))return action.startsWith('BUILD_')
  // Application-specific parameters remain available unless their action is known.
  if(p.name==='JAR_VERSION')return action==='NEXUS_JAR_AND_DEPLOY'
  return true
 })
}
export function invalidJenkinsParameter(params:JenkinsParam[],values:Record<string,string>):JenkinsParam|undefined{
  return params.find(p=>{
    if(values.mode==='rollback'&&p.name==='BRANCH')return false
    const value=values[p.name]??''
    if(p.name==='FRONTEND_NODE_VERSION'&&value.trim()){
      const version=value.trim().toLowerCase().replace(/^(node\s*|v)/,'')
      return value.length>32||!/^([1-9][0-9]*)(\.(0|[1-9][0-9]*)){0,2}$/.test(version)||Number(version.split('.')[0])<10||Number(version.split('.')[0])>2147483647
    }
    if(p.choices?.length)return !p.choices.includes(value)
    // Jenkins permits empty string defaults; only known workflow inputs are required.
    const required=p.name==='IMAGE_REFERENCE'&&values.ACTION==='DEPLOY_EXISTING_IMAGE'||p.name==='BRANCH'&&values.mode==='deploy'||p.name==='IMAGE_VERSION'&&(values.ACTION==='DEPLOY_EXISTING_IMAGE'||!!values.TARGET_ENV&&!values.ACTION)||p.name==='BASELINE_VERSION'&&values.ACTION?.startsWith('REPACKAGE')
    return required&&!value.trim()
  })
}
