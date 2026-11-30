import {test} from 'node:test'
import assert from 'node:assert/strict'
import {endpointIdentity,endpointGroups,spanCategory} from '../src/utils/traceCatalog.ts'

test('health checks, HTTP business requests, RPC methods and scheduled jobs have separate categories',()=>{
 assert.equal(endpointIdentity('GET:/actuator/health').category,'health')
 assert.equal(endpointIdentity('GET:/healthz').category,'health')
 assert.equal(endpointIdentity('POST:/merchant/roles/save').module,'/merchant/roles')
 assert.equal(endpointIdentity('GET:/patient/health/records').category,'business')
 const rpc=endpointIdentity('shopapp-iam/com.example.store.iam.api.authorization.IamAccessQueryService.resolveMemberIdentity(ResolveIdentityQuery)')
 assert.equal(rpc.category,'business');assert.equal(rpc.method,'RPC');assert.equal(rpc.module,'IamAccessQueryService');assert.equal(rpc.title,'resolveMemberIdentity(ResolveIdentityQuery)')
 assert.equal(endpointIdentity('Quartz/job.dailyCleanup').category,'task')
 assert.equal(endpointIdentity('custom-internal-operation').category,'other')
})
test('endpoint groups represent loaded entry points and never call them trace totals',()=>{
 const rows=[{id:'a',name:'GET:/actuator/health'},...['list','save'].map((p,i)=>({id:'b'+i,name:'POST:/admin/roles/'+p})),{id:'c',name:'POST:/merchant/members/save'}]
 const groups=endpointGroups(rows,'business')
 assert.deepEqual(groups.map(g=>[g.name,g.items.length]),[['/admin/roles',2],['/merchant/members',1]])
 assert.equal(endpointGroups(rows,'health').flatMap(g=>g.items).length,1)
 assert.equal(endpointGroups(rows,'business','members')[0].items[0].endpoint.id,'c')
 assert.equal(endpointGroups(rows,'all').flatMap(g=>g.items).length,4)
})
test('span layer and component classify database, connection pool, cache and message operations without altering the waterfall',()=>{
 for(const [layer,component,want] of [['Http','Tomcat','http'],['RPCFramework','Dubbo','rpc'],['Database','Mysql','database'],['Unknown','HikariCP','database'],['Cache','Redis','cache'],['MQ','Kafka','message'],['Unknown','Custom','internal']]){
  assert.equal(spanCategory({endpointName:'operation',layer,component}),want)
 }
 assert.equal(spanCategory({endpointName:'GET:/actuator/health',layer:'Http',component:'Tomcat'}),'health')
})

test('request inspection finds HTTP input when the failing span is a database query',async()=>{
 const {requestSpans,hasRequestParameters,requestSpanKey}=await import('../src/utils/traceCatalog.ts')
 const make=(spanId,serviceCode,type,body,parameters=[])=>({spanId,segmentId:'segment',serviceCode,type,endpointName:'POST:/search',component:'Tomcat',request:{body,parameters}})
 const rows=[{spanId:0,segmentId:'db',serviceCode:'current',isError:true,component:'Mysql'},make(1,'current','Entry',''),make(2,'other','Entry','{"page":2}'),make(3,'current','Exit','{"filter":"active"}'),make(4,'current','Entry','', [{name:'keyword',value:'hello'}])]
 const result=requestSpans(rows,'current')
 assert.equal(result.length,4)
 assert.deepEqual(result.map(v=>v.spanId),[4,3,2,1])
 assert.equal(result.filter(hasRequestParameters).length,3)
 assert.equal(requestSpanKey(result[0]),'segment/4')
})

test('bare gateway paths remain HTTP and preserve health separation without guessing a verb',()=>{
 const e=endpointIdentity('/goods/admin/audit/123/detail?token=secret')
 assert.equal(e.kind,'http');assert.equal(e.method,'HTTP');assert.equal(e.title,'/goods/admin/audit/123/detail');assert.equal(e.module,'/goods/admin')
 assert.equal(endpointIdentity('/actuator/health/readiness').category,'health')
 assert.equal(endpointIdentity('/healthz').category,'health')
 assert.equal(endpointIdentity('/patient/health/records').category,'business')
 assert.equal(endpointIdentity('GET:/healthz').method,'GET')
})
