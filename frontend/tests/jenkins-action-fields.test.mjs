import {test} from 'node:test'
import assert from 'node:assert/strict'
import {visibleJenkinsParameters,jenkinsSubmission,initialJenkinsValues} from '../src/utils/jenkinsParams.ts'
const params=['ACTION','GIT_BRANCH','SECONDARY_BRANCH','IMAGE_VERSION','IMAGE_REFERENCE','BASELINE_VERSION','JAR_VERSION','REPLICAS','CUSTOM_OPTION','RELEASE_ID','CREATE_ONLY','CHECK_ONLY'].map(name=>({name,type:'StringParameterDefinition',defaultValue:''}))
test('release forms show action-specific fields while preserving supported custom inputs',()=>{
 const names=action=>visibleJenkinsParameters(params,{ACTION:action}).map(p=>p.name)
 assert.deepEqual(names('BUILD_AND_DEPLOY'),['ACTION','GIT_BRANCH','SECONDARY_BRANCH','REPLICAS','CUSTOM_OPTION'])
 assert.deepEqual(names('DEPLOY_EXISTING_IMAGE'),['ACTION','IMAGE_VERSION','IMAGE_REFERENCE','REPLICAS','CUSTOM_OPTION'])
 assert.deepEqual(names('REPACKAGE_IMAGE_ONLY'),['ACTION','BASELINE_VERSION','REPLICAS','CUSTOM_OPTION'])
 assert.deepEqual(names('NEXUS_JAR_AND_DEPLOY'),['ACTION','JAR_VERSION','REPLICAS','CUSTOM_OPTION'])
 assert.equal(jenkinsSubmission(params,{ACTION:'DEPLOY_EXISTING_IMAGE',GIT_BRANCH:'release'}).GIT_BRANCH,'release')
 const environment=[{name:'TARGET_ENV',choices:['test-b']},{name:'TARGET_ENV',choices:['dev','test-b']}]
 assert.equal(visibleJenkinsParameters(environment,{}).length,1)
})
test('last release only supplies supported branches and preserves the current environment',()=>{
 const definition=[
  {name:'GIT_BRANCH',type:'StringParameterDefinition',defaultValue:'main'},
  {name:'SECONDARY_BRANCH',type:'ChoiceParameterDefinition',defaultValue:'main',choices:['main','release']},
  {name:'TARGET_ENV',type:'ChoiceParameterDefinition',defaultValue:'test-b',choices:['dev','test-b']},
  {name:'PASSWORD',type:'PasswordParameterDefinition',defaultValue:''},
  {name:'ACTION',type:'ChoiceParameterDefinition',defaultValue:'BUILD_AND_DEPLOY',choices:['BUILD_AND_DEPLOY','DEPLOY_EXISTING_IMAGE']}
 ]
 const values=initialJenkinsValues(definition,'dev',{GIT_BRANCH:'feature/reuse',SECONDARY_BRANCH:'deleted-branch',TARGET_ENV:'test-b',PASSWORD:'old-secret',ACTION:'DEPLOY_EXISTING_IMAGE'})
 assert.equal(values.GIT_BRANCH,'feature/reuse')
 assert.equal(values.SECONDARY_BRANCH,'main')
 assert.equal(values.TARGET_ENV,'dev')
 assert.equal(values.PASSWORD,'')
 assert.equal(values.ACTION,'BUILD_AND_DEPLOY')
 assert.equal(initialJenkinsValues(definition,'dev',{}).GIT_BRANCH,'main')
})
