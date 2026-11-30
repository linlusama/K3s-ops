import {test} from 'node:test'
import assert from 'node:assert/strict'
import {visibleNavigation,contextMode,logLocation,logTargetFromQuery,instanceKey,releaseParametersForInstance} from '../src/utils/workspaceUX.ts'
import {canAccessPage} from '../src/utils/configurationCenter.ts'

test('shared workspace navigation respects each role and independent Nacos access',()=>{
 const developer=visibleNavigation(['page.applications','page.observability','page.nacos'])
 assert.deepEqual(developer.map(g=>g.id),['daily'])
 assert.deepEqual(developer[0].items.map(i=>i.path),['/applications','/observability','/config'])
 const operator=visibleNavigation(['page.nodes','page.workloads','page.access'])
 assert.deepEqual(operator.map(g=>g.id),['resources','administration'])
 assert.deepEqual(operator.flatMap(g=>g.items).map(i=>i.path),['/workloads','/nodes','/access'])
 assert.deepEqual(visibleNavigation(['logs.read']),[])
})
test('cluster pages do not imply business or environment filtering',()=>{
 for(const path of ['/nodes','/environments','/namespaces','/access','/search'])assert.equal(contextMode(path),'cluster')
 for(const path of ['/applications','/workloads','/observability','/ingresses'])assert.equal(contextMode(path),'business-environment')
 assert.equal(contextMode('/settings'),'business')
 assert.equal(contextMode('/storage'),'environment')
 assert.equal(contextMode('/mcp'),'personal')
})
test('separate environment and namespace navigation retains existing page grants without granting new access',()=>{
 const granted=visibleNavigation(['page.environments']).flatMap(g=>g.items)
 assert.deepEqual(granted.map(i=>[i.path,i.label]),[['/environments','环境管理'],['/namespaces','命名空间']])
 assert.equal(canAccessPage('/namespaces',['page.environments']),true)
 assert.equal(canAccessPage('/namespaces',['page.workloads','env.write']),false)
 assert.equal(visibleNavigation(['page.workloads']).flatMap(g=>g.items).some(i=>i.path==='/namespaces'),false)
})
test('diagnostic links carry the exact instance and preserve a large identifier as text',()=>{
 const link=logLocation({namespace:'test-b',kind:'Deployment',name:'api',pod:'api-abc',environment:'test',business:'cyan',range:'7d',keyword:'1912345678901234567'})
 assert.equal(link.path,'/observability')
 assert.deepEqual(link.query,{tab:'logs',ns:'test-b',range:'7d',environment:'test',business:'cyan',run:'1',source:'test-b/deployment/api',pod:'api-abc',keyword:'1912345678901234567',logRange:'7d'})
 assert.deepEqual(logTargetFromQuery(link.query),{source:'test-b/deployment/api',pod:'api-abc',keyword:'1912345678901234567',level:'',run:true,range:'7d'})
 assert.notEqual(instanceKey({ns:'dev',wl:{kind:'deployment',name:'api'}}),instanceKey({ns:'test-b',wl:{kind:'deployment',name:'api'}}))
})
test('detaching a log query preserves its container, execution, fields and independent time range',()=>{
 const fields=[{key:'userId',operator:'equals',value:'1912345678901234567'}]
 const link=logLocation({namespace:'dev',kind:'deployment',name:'api',pod:'api-pod',container:'application',range:'15m',level:'ERROR',previous:true,fields})
 const target=logTargetFromQuery(link.query)
 assert.equal(target.container,'application');assert.equal(target.range,'15m');assert.equal(target.previous,true);assert.equal(target.level,'ERROR');assert.deepEqual(target.fields,fields)
 for(const change of [{container:['wrong']},{container:'x'.repeat(64)},{previous:['1']},{fields:'{"unexpected":1}'},{logRange:'30d'}]){const bad=logTargetFromQuery({...link.query,...change});assert.equal(bad.run,false);assert.ok(bad.error)}
})
test('context mode always retains a reference trace and cannot become an unbounded search',()=>{
 const link=logLocation({namespace:'dev',kind:'deployment',name:'api',pod:'api-old',traceId:'opaque.trace.1912345678901234567',fromTrace:true,contextOnly:true,start:'2026-11-03T07:58:00Z',end:'2026-11-03T08:02:00Z'})
 const target=logTargetFromQuery(link.query);assert.equal(target.contextOnly,true);assert.equal(target.pod,'api-old');assert.equal(target.fromTrace,true);assert.equal(target.traceId,'opaque.trace.1912345678901234567')
 for(const change of [{fromTrace:undefined},{traceId:undefined},{pod:undefined},{logStart:undefined},{pod:['wrong']}]){const bad=logTargetFromQuery({...link.query,...change});assert.equal(bad.run,false);assert.ok(bad.error)}
})
test('malformed diagnostic parameters cannot become an accidental broad search',()=>{
 assert.deepEqual(logTargetFromQuery({source:['dev/deployment/api'],pod:'x'.repeat(254),keyword:{text:'secret'},level:['ERROR'],run:true}),{source:'',pod:'',keyword:'',level:'',run:false})
 assert.equal(logTargetFromQuery({source:'x'.repeat(801),keyword:'x'.repeat(257),level:'bad'}).source,'')
 assert.equal(logLocation({namespace:'dev',keyword:'x'.repeat(300)}).query.keyword.length,256)
})
test('trace log links restore the absolute window and reject broken trace targets before auto querying',()=>{
 const link=logLocation({namespace:'dev',kind:'deployment',name:'api',traceId:'1912345678901234567.[opaque]',start:'2026-10-26T08:58:00Z',end:'2026-10-26T09:02:00Z'})
 const target=logTargetFromQuery(link.query)
 assert.equal(target.traceId,'1912345678901234567.[opaque]');assert.equal(target.start,'2026-10-26T08:58:00.000Z');assert.equal(target.run,true)
 for(const overrides of [{traceId:['foreign']},{traceId:'x'.repeat(257)},{traceId:'bad\nid'},{logEnd:undefined},{logStart:'bad'},{logEnd:'2026-10-20T09:00:00Z'}]){
  const invalid=logTargetFromQuery({...link.query,...overrides})
  assert.equal(invalid.run,false);assert.ok(invalid.error)
 }
})
test('release parameters cannot silently use another environment or mutate Jenkins definitions',()=>{
 const params=[{name:'TARGET_ENV',type:'ChoiceParameterDefinition',defaultValue:'test-a',choices:['test-a','test-b','dev']},{name:'ACTION',type:'ChoiceParameterDefinition',defaultValue:'BUILD_AND_DEPLOY',choices:['BUILD_AND_DEPLOY','ROLLBACK']},{name:'BRANCH',type:'StringParameterDefinition',defaultValue:'main'}]
 const result=releaseParametersForInstance(params,'test-b')
 assert.equal(result.unsupportedParameter,undefined)
 assert.deepEqual(result.params[0].choices,['test-b'])
 assert.equal(result.params[0].defaultValue,'test-b')
 assert.deepEqual(result.params[1].choices,['BUILD_AND_DEPLOY'])
 assert.equal(params[0].defaultValue,'test-a')
 assert.deepEqual(params[0].choices,['test-a','test-b','dev'])
 assert.equal(releaseParametersForInstance(params,'staging').unsupportedParameter,'TARGET_ENV')
 const text=releaseParametersForInstance([{name:'TEST_ENV',type:'StringParameterDefinition',defaultValue:'test-a'}],'dev')
 assert.equal(text.params[0].defaultValue,'dev')
})
