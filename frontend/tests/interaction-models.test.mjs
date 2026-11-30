import { test } from 'node:test'
import assert from 'node:assert/strict'
import { resourceEntry, safeWebUrl } from '../src/utils/resourceEntries.ts'
test('Ingress and NodePort entries for the same Service stay distinct and use the configured URL',()=>{
 const base={name:'cyan-api',namespace:'test-b',group:'backend',servicePort:8080,nodePort:0,clusterDNS:'cyan-api.test-b.svc.cluster.local:8080'}
 const a=resourceEntry({...base,accessType:'ingress'},'test-b','https://api.example.org/v1')
 const b=resourceEntry({...base,accessType:'ingress'},'test-b','https://other.example.org/v1')
 const c=resourceEntry({...base,accessType:'nodeport',nodePort:31234},'test-b','http://192.0.2.10:31234')
 assert.equal(a.href,'https://api.example.org/v1');assert.equal(a.protocol,'HTTPS')
 assert.equal(new Set([a.id,b.id,c.id]).size,3)
})
import { initialJenkinsValues, jenkinsSubmission, invalidJenkinsParameter } from '../src/utils/jenkinsParams.ts'
const params=[{name:'mode',type:'ChoiceParameterDefinition',defaultValue:'',choices:['deploy','rollback']},{name:'TEST_ENV',type:'ChoiceParameterDefinition',defaultValue:'test-b',choices:['test-b','test-a']},{name:'BRANCH',type:'StringParameterDefinition',defaultValue:''}]
test('Jenkins defaults use real choices and only supported environments',()=>{
  assert.deepEqual(initialJenkinsValues(params,'test-a'),{mode:'deploy',TEST_ENV:'test-a',BRANCH:''})
  assert.equal(initialJenkinsValues(params,'production').TEST_ENV,'test-b')
  assert.equal(initialJenkinsValues([{name:'FLAG',type:'BooleanParameterDefinition',defaultValue:''}]).FLAG,'false')
})
test('rollback omits branch, deploy validates it, unknown parameters cannot be submitted',()=>{
  const values=initialJenkinsValues(params)
  assert.equal(invalidJenkinsParameter(params,values).name,'BRANCH')
  values.mode='rollback';values.EXTRA='unexpected'
  assert.equal(invalidJenkinsParameter(params,values),undefined)
  assert.deepEqual(jenkinsSubmission(params,values),{mode:'rollback',TEST_ENV:'test-b'})
  values.mode='deploy';values.BRANCH='release/2026-10'
  assert.equal(invalidJenkinsParameter(params,values),undefined)
  values.TEST_ENV='not-in-job';assert.equal(invalidJenkinsParameter(params,values).name,'TEST_ENV')
})
const row={name:'mysql-test-b',namespace:'test-b',group:'middleware',addresses:[],servicePort:3306,nodePort:31306,clusterDNS:'mysql.test-b.svc'}
test('database ports never become web links; namespace and DNS remain attached',()=>{
  const r=resourceEntry(row,'fallback','http://192.0.2.237:31306')
  assert.equal(r.href,'');assert.equal(r.category,'connection');assert.equal(r.address,'192.0.2.237:31306');assert.equal(r.namespace,'test-b');assert.equal(r.clusterDNS,row.clusterDNS)
})
test('web consoles preserve paths and reject unsafe URL protocols or embedded credentials',()=>{
  for(const url of ['javascript:alert(1)','data:text/html,test','file:///tmp/test','https://user:password@example.com'])assert.equal(safeWebUrl(url),'')
  const nacos=resourceEntry({...row,name:'nacos',servicePort:8848},'test-b','http://192.0.2.237:30848?lang=zh')
  assert.equal(nacos.href,'http://192.0.2.237:30848/nacos?lang=zh')
  const ui=resourceEntry({...row,name:'redis-commander',servicePort:8081},'test-b','http://192.0.2.237:30001/ui')
  assert.equal(ui.href,'http://192.0.2.237:30001/ui');assert.equal(ui.category,'tools')
})
