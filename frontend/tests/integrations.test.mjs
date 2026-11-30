import { test } from 'node:test'
import assert from 'node:assert/strict'
import { catalogJob, harborImage,applicationJobBindings } from '../src/utils/integrations.ts'
import { initialJenkinsValues, invalidJenkinsParameter, normalizeJenkinsParams, jenkinsSubmission } from '../src/utils/jenkinsParams.ts'
test('Git builds need no existing image while deploy-existing requires a full image reference',()=>{
 const params=[{name:'IMAGE_REFERENCE',type:'StringParameterDefinition',defaultValue:''}]
 assert.equal(invalidJenkinsParameter(params,{ACTION:'BUILD_AND_DEPLOY',IMAGE_REFERENCE:''}),undefined)
 assert.equal(invalidJenkinsParameter(params,{ACTION:'DEPLOY_EXISTING_IMAGE',IMAGE_REFERENCE:''}).name,'IMAGE_REFERENCE')
 assert.equal(invalidJenkinsParameter(params,{ACTION:'DEPLOY_EXISTING_IMAGE',IMAGE_REFERENCE:'registry.test/cyan/api@sha256:123'}),undefined)
})
test('registry mapping uses exact host, port and repository, including digests',()=>{
 assert.deepEqual(harborImage('registry.local:5000/cyan/fe-admin:v1','http://registry.local:5000'),{repo:'cyan/fe-admin',tag:'v1',digest:'',image:'registry.local:5000/cyan/fe-admin:v1'})
 assert.equal(harborImage('registry.local:5000/cyan/nested/app@sha256:123','http://registry.local:5000').repo,'cyan/nested/app')
 assert.equal(harborImage('registry.local/cyan/app:v1','http://registry.local:5000'),null)
 assert.equal(harborImage('docker.io/nginx:latest','http://registry.local'),null)
 assert.equal(harborImage('registry.local/cyan/app','http://registry.local').tag,'latest')
})
test('job matching requires a catalog entry and rejects ambiguous suffixes',()=>{
 const jobs=[{name:'cyan/app-k8s'},{name:'gold/app-k8s'}]
 assert.equal(catalogJob(jobs,'app-k8s'),undefined)
 assert.equal(catalogJob(jobs,'missing'),undefined)
 assert.equal(catalogJob(jobs,''),undefined)
 assert.equal(catalogJob(jobs,'cyan/app-k8s'),jobs[0])
 assert.equal(catalogJob(jobs.slice(0,1),'app-k8s'),jobs[0])
})
test('publishing links remain separate for development and test instances of one application',()=>{
 const jobs=[{name:'SHOPAPP/DEV-PC-FE-K8S'},{name:'SHOPAPP/TEST-B-PC-FE-K8S'}]
 const instances=['dev','test-b'].map(ns=>({ns,wl:{kind:'deployment',name:'shopapp-fe-pc'}}))
 const catalog={'dev/deployment/shopapp-fe-pc':{jenkinsJob:jobs[0].name},'test-b/deployment/shopapp-fe-pc':{jenkinsJob:jobs[1].name}}
 const links=applicationJobBindings(jobs,catalog,instances)
 assert.equal(links.length,2);assert.ok(links.every(link=>!!link.job));assert.notEqual(links[0].job,links[1].job)
 assert.equal(links.find(link=>link.namespace==='dev').job.name,jobs[0].name)
 assert.equal(links.find(link=>link.namespace==='test-b').job.name,jobs[1].name)
 const missing=applicationJobBindings(jobs,{'dev/deployment/shopapp-fe-pc':catalog['dev/deployment/shopapp-fe-pc']},instances)
 assert.equal(missing[1].job,undefined);assert.equal(missing[1].configured,'');assert.equal(missing[0].job.name,jobs[0].name)
})
test('Jenkins optional fields stay empty while deploy-existing requires an image',()=>{
 const params=[{name:'ACTION',type:'ChoiceParameterDefinition',choices:['REPACKAGE_BASELINE','DEPLOY_EXISTING_IMAGE'],defaultValue:'REPACKAGE_BASELINE'},...['GIT_BRANCH','SECONDARY_BRANCH','IMAGE_VERSION'].map(name=>({name,type:'StringParameterDefinition',defaultValue:''}))]
 const values=initialJenkinsValues(params)
 assert.equal(invalidJenkinsParameter(params,values),undefined)
 values.ACTION='DEPLOY_EXISTING_IMAGE'
 assert.equal(invalidJenkinsParameter(params,values).name,'IMAGE_VERSION')
 values.IMAGE_VERSION='v1';assert.equal(invalidJenkinsParameter(params,values),undefined)
})
test('duplicate Jenkins stubs preserve one complete definition in either order',()=>{
 const stub={name:'ACTION',type:'StringParameterDefinition',defaultValue:'BUILD_AND_DEPLOY'}
 const full={name:'ACTION',type:'ChoiceParameterDefinition',defaultValue:'DEPLOY_EXISTING_IMAGE',description:'发布方式',choices:['BUILD_AND_DEPLOY','DEPLOY_EXISTING_IMAGE','DEPLOY_EXISTING_IMAGE']}
 const branch={name:'GIT_BRANCH',type:'StringParameterDefinition',defaultValue:'release',description:'代码分支'}
 for(const inputs of [[stub,branch,full],[full,branch,stub]]){
   const params=normalizeJenkinsParams(inputs)
   assert.equal(params.length,2);assert.equal(params[0].type,'ChoiceParameterDefinition')
   assert.deepEqual(params[0].choices,['BUILD_AND_DEPLOY','DEPLOY_EXISTING_IMAGE'])
   assert.equal(params[0].description,'发布方式');assert.equal(params[0].defaultValue,'DEPLOY_EXISTING_IMAGE')
   assert.deepEqual(jenkinsSubmission(params,initialJenkinsValues(params)),{ACTION:'DEPLOY_EXISTING_IMAGE',GIT_BRANCH:'release'})
 }
 assert.deepEqual(normalizeJenkinsParams(null),[])
})
test('a password definition is never downgraded to a visible duplicate string',()=>{
 const params=normalizeJenkinsParams([{name:'TOKEN',type:'PasswordParameterDefinition',defaultValue:'hidden'},{name:'TOKEN',type:'StringParameterDefinition',defaultValue:'sensitive',description:'口令'}])
 assert.equal(params.length,1);assert.equal(params[0].type,'PasswordParameterDefinition');assert.equal(params[0].defaultValue,'')
})
