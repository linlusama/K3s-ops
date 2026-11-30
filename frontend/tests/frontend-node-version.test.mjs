import {test} from 'node:test'
import assert from 'node:assert/strict'
import {visibleJenkinsParameters,initialJenkinsValues,invalidJenkinsParameter,jenkinsSubmission} from '../src/utils/jenkinsParams.ts'
const params=[{name:'FRONTEND_NODE_VERSION',type:'StringParameterDefinition',defaultValue:''}]
test('Node selection accepts aliases and exact versions and rejects executable input',()=>{
 for(const value of ['','node18','18','v18.20.8','Node 22','18.20'])assert.equal(invalidJenkinsParameter(params,{FRONTEND_NODE_VERSION:value}),undefined,value)
 for(const value of ['18;id','$(env)','18-alpine','9','18.01','lts'])assert.equal(invalidJenkinsParameter(params,{FRONTEND_NODE_VERSION:value})?.name,'FRONTEND_NODE_VERSION',value)
})
test('Node selection only appears for source builds and remains a release parameter',()=>{
 for(const ACTION of ['BUILD_AND_DEPLOY','BUILD_IMAGE_ONLY',''])assert.equal(visibleJenkinsParameters(params,{ACTION}).length,1)
 for(const ACTION of ['DEPLOY_EXISTING_IMAGE','REPACKAGE_BASELINE','NEXUS_JAR_AND_DEPLOY'])assert.equal(visibleJenkinsParameters(params,{ACTION}).length,0)
 assert.equal(visibleJenkinsParameters(params,{mode:'rollback'}).length,0)
 assert.equal(initialJenkinsValues(params,'dev',{FRONTEND_NODE_VERSION:'node18'}).FRONTEND_NODE_VERSION,'node18')
 assert.deepEqual(jenkinsSubmission(params,{FRONTEND_NODE_VERSION:'node18'}),{FRONTEND_NODE_VERSION:'node18'})
 assert.equal(initialJenkinsValues(params,'test-b',{}).FRONTEND_NODE_VERSION,'')
})
