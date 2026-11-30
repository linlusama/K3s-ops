import {test} from 'node:test'
import assert from 'node:assert/strict'
import {applicationDirectory,applicationHealth,pendingCreation,historicalFailure,creationFailure,configurationFailure,partitionApplicationBusinesses} from '../src/utils/applicationDirectory.ts'

test('reclassifying one environment never moves a same-name application in another namespace into common',()=>{
 const instances=[{env:'dev',ns:'dev',wl:{name:'shared-api'}},{env:'test-b',ns:'test-b',wl:{name:'shared-api'}},{env:'test-a',ns:'test-a',wl:{name:'shared-api'}}]
 const rows=partitionApplicationBusinesses([{name:'shared-api',instances}],i=>i.ns==='dev'?'cyan':'gold')
 assert.equal(rows.length,2);assert.notEqual(rows[0].key,rows[1].key);assert.equal(rows[0].name,rows[1].name)
 assert.deepEqual(rows.map(r=>r.instances.map(i=>i.ns)),[['dev'],['test-b','test-a']])
 assert.equal(rows.flatMap(r=>r.instances).length,instances.length)
})

const record=(overrides={})=>({namespace:'dev',environment:'dev',kind:'deployment',name:'shopapp-course-api',business:'gold',jobId:'rel-create',jenkinsJob:'SHOPAPP/DEV-SHOP-APP-COURSE-API-BE-K8S',state:'failed_execute',publish:true,createdAt:'2026-10-22T13:45:00Z',updatedAt:'2026-10-22T14:54:48Z',...overrides})
const namespaces=new Map([['dev','dev'],['test-b','test']])
test('failed new application remains visible and never looks healthy with zero Pods',()=>{
 const rows=applicationDirectory([], [record()],namespaces)
 assert.equal(rows.length,1);assert.equal(rows[0].instances[0].runtime,'missing')
 assert.deepEqual(applicationHealth(rows[0]),{sev:'danger',text:'创建失败'})
 assert.equal(pendingCreation(rows[0]).jobId,'rel-create')
})
test('creating, draft, cancelled and absent completed applications have truthful states',()=>{
 for(const [r,want] of [[{state:'executing'},'创建中'],[{state:'succeeded',publish:false},'待首次部署'],[{state:'cancelled'},'创建已取消'],[{state:'succeeded'},'工作负载缺失']]){
  const g=applicationDirectory([],[record(r)],namespaces)[0];assert.equal(applicationHealth(g).text,want);assert.notEqual(applicationHealth(g).sev,'ok')
 }
 const g=applicationDirectory([],[record()],namespaces,new Set(['dev']))[0];assert.equal(applicationHealth(g).text,'运行状态未获取')
})
test('workload appearance replaces the pending row even when its application label differs',()=>{
 const wl={namespace:'dev',kind:'deployment',name:'shopapp-course-api',desired:1,ready:1,images:['registry/gold/course:b4-dev'],podTotal:1,podAttention:0,createdAt:'now',labels:{app:'shopapp-course'}}
 const rows=applicationDirectory([{env:'dev',ns:'dev',wl}],[record({state:'succeeded'})],namespaces)
 assert.equal(rows.length,1);assert.equal(rows[0].name,'shopapp-course');assert.equal(rows[0].instances.length,1)
 assert.equal(pendingCreation(rows[0]),undefined);assert.equal(applicationHealth(rows[0]).sev,'ok')
 assert.equal(wl.creation,undefined)
})
test('active verification stays visible while terminal attempts remain separate from runtime health',()=>{
 const wl={namespace:'dev',kind:'deployment',name:'shopapp-course-api',desired:1,ready:1,images:[],podTotal:1,podAttention:0,createdAt:'now'}
 for(const [state,text] of [['verifying','部署验证中'],['cancelling','正在取消发布'],['failed_verify','正常'],['failed_execute','正常'],['failed_preflight','正常'],['partial','正常'],['succeeded','正常']]){
  const row=applicationDirectory([{env:'dev',ns:'dev',wl}],[record({state})],namespaces)[0]
  assert.equal(applicationHealth(row).text,text)
  assert.equal(!!creationFailure(row),['failed_preflight','failed_execute','failed_verify','partial'].includes(state))
 }
})
test('records from unlisted namespaces are excluded and exact namespace/kind identities stay separate',()=>{
 const rows=applicationDirectory([],[record(),record({namespace:'test-b',environment:'test',kind:'statefulset'}),record({namespace:'foreign',name:'private'})],namespaces)
 assert.equal(rows.length,1);assert.equal(rows[0].instances.length,2);assert.deepEqual(rows[0].instances.map(i=>i.ns),['dev','test-b'])
})
test('creation recovery evidence stays distinct from live health and the failed task notice',()=>{
 const image='registry/gold/course@sha256:'+'a'.repeat(64)
 const wl={namespace:'dev',kind:'deployment',name:'shopapp-course-api',desired:1,ready:1,images:['registry/gold/course@sha256:'+'b'.repeat(64)],podTotal:1,podAttention:0,createdAt:'now'}
 const group=(recordOverrides={},workloadOverrides={})=>applicationDirectory([{env:'dev',ns:'dev',wl:{...wl,...workloadOverrides}}],[record({state:'failed_verify',image,...recordOverrides})],namespaces)[0]
 assert.equal(applicationHealth(group()).text,'正常')
 assert.equal(historicalFailure(group()).jobId,'rel-create')
 for(const images of [[image],['registry/gold/course:latest'],['other/course@sha256:'+'b'.repeat(64)],[]]){
  assert.equal(applicationHealth(group({}, {images})).text,'正常')
  assert.equal(creationFailure(group({}, {images})).jobId,'rel-create')
  assert.equal(historicalFailure(group({}, {images})),undefined)
 }
 assert.equal(applicationHealth(group({type:'application-config'})).text,'正常')
 assert.equal(configurationFailure(group({type:'application-config'})).jobId,'rel-create')
 assert.equal(applicationHealth(group({state:'verifying'})).text,'部署验证中')
 assert.equal(applicationHealth(group({}, {ready:0})).text,'运行异常')
 assert.equal(applicationHealth(group({}, {podAttention:1})).text,'运行异常')
})
test('configuration failure is retained separately from current workload health',()=>{
 const wl={namespace:'dev',kind:'deployment',name:'shopapp-course-api',desired:1,ready:1,images:[],podTotal:1,podAttention:0,createdAt:'now'}
 for(const [state,text] of [['failed_execute','正常'],['failed_verify','正常'],['failed_preflight','正常'],['partial','正常'],['verifying','部署验证中'],['succeeded','正常']]){
  const row=applicationDirectory([{env:'dev',ns:'dev',wl}],[record({type:'application-config',state})],namespaces)[0]
  assert.equal(applicationHealth(row).text,text)
  assert.equal(!!configurationFailure(row),['failed_execute','failed_verify','failed_preflight','partial'].includes(state))
 }
 const unhealthy=applicationDirectory([{env:'dev',ns:'dev',wl:{...wl,ready:0}}],[record({type:'application-config',state:'failed_verify'})],namespaces)[0]
 assert.equal(applicationHealth(unhealthy).text,'运行异常')
 assert.equal(configurationFailure(unhealthy).jobId,'rel-create')
 const missing=applicationDirectory([],[record({type:'application-config',state:'failed_execute'})],namespaces)[0]
 assert.equal(applicationHealth(missing).text,'配置更新失败')
 assert.equal(configurationFailure(missing),undefined)
 const draft=applicationDirectory([],[record({type:'application-config',state:'succeeded',publish:false})],namespaces)[0]
 assert.equal(applicationHealth(draft).text,'待首次部署')
})
test('a later verified deployment recovers Git creation even when its failed build never resolved an image',()=>{
 const image='registry/gold/goods@sha256:'+'b'.repeat(64)
 const verifiedDeployment={releaseId:'goods-release-3',image,verifiedAt:'2026-10-23T06:27:00Z'}
 const wl={namespace:'dev',kind:'deployment',name:'shopapp-course-api',desired:1,ready:1,images:[image],podTotal:1,podAttention:0,createdAt:'now'}
 const group=(r={},w={})=>applicationDirectory([{env:'dev',ns:'dev',wl:{...wl,...w}}],[record({type:'application-create',image:'',verifiedDeployment,...r})],namespaces)[0]
 assert.equal(applicationHealth(group()).text,'正常')
 assert.equal(historicalFailure(group()).jobId,'rel-create')
 assert.equal(applicationHealth(group({image})).text,'正常')
 for(const proof of [undefined,{...verifiedDeployment,verifiedAt:'2026-10-21T00:00:00Z'},{...verifiedDeployment,verifiedAt:'invalid'},{...verifiedDeployment,image:'registry/gold/goods:latest'},{...verifiedDeployment,image:'registry/gold/other@sha256:'+'b'.repeat(64)}]){
  assert.equal(applicationHealth(group({verifiedDeployment:proof})).text,'正常')
  assert.equal(creationFailure(group({verifiedDeployment:proof})).jobId,'rel-create')
  assert.equal(historicalFailure(group({verifiedDeployment:proof})),undefined)
 }
 assert.equal(applicationHealth(group({state:'verifying'})).text,'部署验证中')
 assert.equal(applicationHealth(group({}, {ready:0})).text,'运行异常')
 assert.equal(applicationHealth(group({}, {podAttention:1})).text,'运行异常')
 assert.equal(applicationHealth(group({}, {images:[]})).text,'正常')
 assert.equal(applicationHealth(group({}, {images:['registry/gold/goods:latest']})).text,'正常')
 assert.equal(historicalFailure(group({}, {images:[]})),undefined)
 assert.equal(historicalFailure(group({}, {images:['registry/gold/goods:latest']})),undefined)
 const missing=applicationDirectory([],[record({type:'application-create',verifiedDeployment})],namespaces)[0]
 assert.equal(applicationHealth(missing).text,'创建失败')
})

test('observatory aggregates two ready environments without presenting a failed dev creation as a live outage',()=>{
 const instance=ns=>({env:ns,ns,wl:{namespace:ns,kind:'deployment',name:'observatory',desired:1,ready:1,images:['registry/common/observatory:release'],podTotal:1,podAttention:0,podFailed:0,createdAt:'now'}})
 const failed=record({type:'application-create',name:'observatory',business:'common',image:'registry/common/observatory:release'})
 const rows=applicationDirectory([instance('test-b'),instance('dev')],[failed],namespaces)
 assert.equal(rows.length,1)
 assert.deepEqual(applicationHealth(rows[0]),{sev:'ok',text:'正常'})
 assert.equal(rows[0].instances.reduce((n,i)=>n+i.wl.ready,0),2)
 assert.equal(creationFailure(rows[0]).namespace,'dev')
 assert.equal(creationFailure(rows[0]).jobId,'rel-create')
 assert.equal(historicalFailure(rows[0]),undefined)
 assert.equal(failed.state,'failed_execute')
 const unhealthy=applicationDirectory([instance('test-b'),{...instance('dev'),wl:{...instance('dev').wl,ready:0,podFailed:1}}],[failed],namespaces)[0]
 assert.equal(applicationHealth(unhealthy).text,'运行异常')
 assert.equal(creationFailure(unhealthy).jobId,'rel-create')
 const unavailable=applicationDirectory([instance('test-b')],[failed],namespaces,new Set(['dev']))[0]
 assert.equal(applicationHealth(unavailable).text,'运行状态未获取')
 assert.equal(creationFailure(unavailable),undefined)
})
