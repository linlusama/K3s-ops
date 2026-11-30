import {test} from 'node:test'
import assert from 'node:assert/strict'
import {resourceEntry,groupResourceEntries,resourceGroupMatches} from '../src/utils/resourceEntries.ts'
import {directoryScore,directoryIdentity,previewConnections,directoryPreferences,directoryPreferenceKey} from '../src/utils/directoryEntries.ts'
function endpoint(name,ns,port,address,extra={}){return resourceEntry({name,namespace:ns,group:'backend',accessType:'nodeport',workloads:['Deployment/'+name],nodePort:port+10000,servicePort:port,...extra},ns,address,0,{ports:[(port===20880?'dubbo':'http')+' '+port]})}
function services(){return groupResourceEntries([
 endpoint('courseapp-org','dev',8080,'http://192.0.2.235:31080'),
 endpoint('courseapp-org','dev',8080,'http://192.0.2.237:31080'),
 endpoint('courseapp-org','dev',20880,'http://192.0.2.235:32400'),
 endpoint('courseapp-org','test-b',8080,'https://org.test.example/',{accessType:'ingress'}),
 endpoint('courseapp-other','test-b',8080,'http://host/courseapp-org')
])}
test('directory search combines business, environment, alias and port terms in any order',()=>{
 const dev=services().find(s=>s.namespace==='dev');const identity={title:'课程机构端',code:'courseapp-org',purpose:'机构管理'}
 for(const q of ['课程 dev Dubbo','32400 机构','  ＤＥＶ  课程  ','courseapp-org dev'])assert.ok(directoryScore(dev,q,identity,'Cyan 课程 业务前端')>0,q)
 assert.equal(directoryScore(dev,'课程 test-b',identity,'Cyan 课程'),-1)
 assert.equal(resourceGroupMatches(dev,'dev 32400'),true)
 assert.equal(directoryScore(dev,'课程 不存在',identity,'Cyan 课程'),-1)
})
test('an exact service name ranks above names embedded in addresses',()=>{
 const all=services(),one=all.find(s=>s.name==='courseapp-org'),incidental=all.find(s=>s.name==='courseapp-other')
 assert.ok(directoryScore(one,'courseapp-org',directoryIdentity(one,[]))>directoryScore(incidental,'courseapp-org',directoryIdentity(incidental,[])))
})
test('compact cards retain mixed HTTP and Dubbo access and reveal a searched hidden address',()=>{
 const group=services().find(s=>s.namespace==='dev'),original=JSON.stringify(group)
 assert.deepEqual(previewConnections(group).map(e=>e.protocol),['HTTP','Dubbo'])
 assert.deepEqual(previewConnections(group,'课程 dev').map(e=>e.protocol),['HTTP','Dubbo'])
 assert.equal(previewConnections(group,'32400')[0].protocol,'Dubbo')
 assert.ok(previewConnections(group,'192.0.2.237').some(e=>e.address.includes('192.0.2.237')))
 assert.equal(JSON.stringify(group),original,'preview does not drop or reorder stored endpoints')
})
test('catalog display names are scoped to the matching workload and namespace',()=>{
 const dev=services().find(s=>s.namespace==='dev')
 const catalog=[{namespace:'dev',kind:'deployment',name:'courseapp-org',displayName:'开发机构平台'},{namespace:'test-b',kind:'deployment',name:'courseapp-org',displayName:'测试机构平台'}]
 assert.equal(directoryIdentity(dev,catalog).title,'开发机构平台')
 assert.notEqual(directoryIdentity(services().find(s=>s.name==='courseapp-other'),catalog).title,'开发机构平台')
})
test('optional directory preferences tolerate corrupt storage and separate accounts',()=>{
 assert.deepEqual(directoryPreferences(null),{layout:'list',favorites:[]})
 assert.deepEqual(directoryPreferences({layout:'broken',favorites:['dev/Deployment/org','dev/Deployment/org',null,42,'']}),{layout:'list',favorites:['dev/Deployment/org']})
 assert.equal(directoryPreferences({layout:'list',favorites:Array.from({length:800},(_,i)=>'id'+i)}).favorites.length,500)
 assert.notEqual(directoryPreferenceKey('admin'),directoryPreferenceKey('reader'))
 assert.equal(directoryPreferenceKey(''),'')
})

test('directory metadata edits apply to one exact workload without changing mixed-protocol addresses',async()=>{
 const {directoryCategory,directoryTarget}=await import('../src/utils/directoryEntries.ts')
 const dev=services().find(s=>s.namespace==='dev'),other=services().find(s=>s.namespace==='test-b'),original=JSON.stringify(dev.entries)
 const target=directoryTarget(dev),catalog=[{...target,displayName:'新机构平台',directoryCode:'cyan-org-portal',directoryCategory:'backend',directoryPurpose:'机构业务管理 API',businessGroup:'cyan'}]
 assert.deepEqual(directoryIdentity(dev,catalog),{title:'新机构平台',code:'cyan-org-portal',purpose:'机构业务管理 API'})
 assert.equal(directoryCategory(dev,catalog),'backend')
 assert.notEqual(directoryIdentity(other,catalog).title,'新机构平台')
 assert.ok(directoryScore(dev,'cyan-org-portal 管理',directoryIdentity(dev,catalog))>=0)
 assert.equal(JSON.stringify(dev.entries),original);assert.ok(dev.entries.some(e=>e.protocol==='Dubbo'))
})
test('shared service metadata is separate from its multiple backing applications',async()=>{
 const {directoryTarget,directoryCatalogEntry}=await import('../src/utils/directoryEntries.ts')
 const group={namespace:'dev',name:'shared',workloads:['deployment/a','deployment/b'],entries:[{name:'shared',namespace:'dev'}]}
 assert.deepEqual(directoryTarget(group),{namespace:'dev',kind:'service',name:'shared'})
 const catalog=[{namespace:'dev',kind:'deployment',name:'a',displayName:'应用 A'},{namespace:'dev',kind:'service',name:'shared',displayName:'共享业务入口'}]
 assert.equal(directoryCatalogEntry(group,catalog).kind,'service');assert.equal(directoryIdentity(group,catalog).title,'共享业务入口')
 assert.equal(directoryTarget({...group,namespace:'external'}),null)
})
