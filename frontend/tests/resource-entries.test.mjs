import {test} from 'node:test'
import assert from 'node:assert/strict'
import {resourceEntry,groupResourceEntries,resourceCategoryMatches,resourceGroupMatches,safeWebUrl} from '../src/utils/resourceEntries.ts'

function row(name,port,extra={}) {
  return {name,namespace:'test-b',group:'backend',accessType:'nodeport',workloads:['Deployment/'+name],addresses:[],servicePort:port,nodePort:31000,clusterDNS:`${name}.test-b.svc.cluster.local:${port}`,...extra}
}
function entry(name,port,address,extra={},ports=[]) {
  return resourceEntry(row(name,port,extra),'test-b',address,0,{ports})
}

test('HTTP, Dubbo and Ingress entries are kept together, with namespace isolation',()=>{
  const input=[entry('fortis',8094,'http://192.0.2.235:30904',{},['http 8094']),entry('fortis',20880,'http://192.0.2.235:31080',{},['dubbo 20880']),entry('fortis',8094,'https://fortis.example.com/',{accessType:'ingress',nodePort:0}),entry('fortis',8094,'http://192.0.2.235:30905',{namespace:'dev'})]
  const result=groupResourceEntries(input)
  assert.equal(result.length,2)
  const testb=result.find(g=>g.namespace==='test-b')
  assert.equal(testb.entries.length,3)
  assert.equal(testb.entries[0].accessType,'ingress')
  assert.equal(resourceCategoryMatches(testb,'backend'),true)
  assert.equal(resourceCategoryMatches(testb,'connection'),true)
  assert.equal(resourceGroupMatches(testb,'31080'),true)
  assert.equal(testb.entries.length,3,'searching a port does not remove the other service endpoints')
})

test('Kubernetes port names classify arbitrary RPC and TCP ports without browser links',()=>{
  const dubbo=entry('custom-provider',25000,'http://host:31500',{},['dubbo 25000→25001'])
  assert.equal(dubbo.protocol,'Dubbo');assert.equal(dubbo.href,'');assert.equal(dubbo.address,'host:31500')
  const tcp=entry('cui-connector',9000,'http://host:31900',{},['tcp 9000'])
  assert.equal(tcp.protocol,'TCP / RPC');assert.equal(tcp.href,'')
  const udp=entry('dns',53,'http://host:31053',{},['dns 53/UDP'])
  assert.equal(udp.protocol,'UDP');assert.equal(udp.href,'')
  assert.equal(entry('http-app',20880,'http://host:31080',{},['http 20880']).protocol,'HTTP')
})

test('managed port mappings keep their declared protocol and group by workload',()=>{
  const base={workloads:['deployment/app']}
  const web=entry('ops-nodeport-alpha',3306,'https://host:31001/',{...base,protocol:'HTTPS',nodePort:31001})
  const tcp=entry('ops-nodeport-beta',8080,'host:31002',{...base,protocol:'TCP',nodePort:31002})
  const udp=entry('ops-nodeport-gamma',8080,'host:31003',{...base,protocol:'UDP',nodePort:31003})
  assert.equal(web.href,'https://host:31001/')
  assert.equal(web.protocol,'HTTPS')
  assert.equal(tcp.protocol,'TCP')
  assert.equal(udp.protocol,'UDP')
  assert.equal(tcp.href,'')
  assert.equal(udp.href,'')
  const [group]=groupResourceEntries([web,tcp,udp])
  assert.equal(group.name,'app')
  assert.equal(group.entries.length,3)
  assert.equal(resourceGroupMatches(group,'31003'),true)
})

test('fallbacks cover legacy Dubbo ports and distinguish Nacos console from client gRPC',()=>{
  for(const port of [20880,20881,20883,20885,20887])assert.equal(entry('legacy',port,'http://host:31080').protocol,'Dubbo')
  assert.equal(entry('cui-wecom',40880,'http://host:31488').protocol,'Dubbo')
  const console=entry('nacos-example-team',8848,'http://host:30849',{group:'middleware'},['http 8848'])
  assert.equal(console.href,'http://host:30849/nacos')
  assert.equal(entry('nacos-example-team',9848,'http://host:31849',{group:'middleware'},['grpc-client 9848']).href,'')
  assert.equal(entry('redis-access',26379,'http://host:31380',{group:'middleware'},['sentinel 26379']).protocol,'Redis Sentinel')
})

test('a dedicated RPC Service and explicit migration alias share their confirmed workload',()=>{
  const http=entry('cyan',8078,'http://host:31078')
  const rpc=entry('cyan-dubbo',20883,'http://host:31083',{workloads:['Deployment/cyan']},['dubbo 20883'])
  const alias=entry('old-cyan',8078,'http://host:31079',{aliasFor:'cyan',workloads:[]})
  const result=groupResourceEntries([http,rpc,alias,http])
  assert.equal(result.length,1);assert.equal(result[0].name,'cyan');assert.equal(result[0].entries.length,3)
  const separate=entry('other-service',20880,'http://host:31084',{workloads:[]})
  assert.equal(groupResourceEntries([http,separate]).length,2)
})

test('unsafe URLs are never browser actions and middleware retains all addresses',()=>{
  for(const value of ['javascript:alert(1)','data:text/html,test','https://user:password@host/'])assert.equal(safeWebUrl(value),'')
  const items=[entry('mysql',3306,'http://host-a:31306',{group:'middleware'},['mysql 3306']),entry('mysql',3306,'http://host-b:31306',{group:'middleware'},['mysql 3306'])]
  const group=groupResourceEntries(items)[0]
  assert.equal(group.entries.length,2);assert.equal(group.category,'connection')
  assert.equal(resourceGroupMatches(group,'host-b'),true)
})
