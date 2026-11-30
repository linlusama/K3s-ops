import {test} from 'node:test'
import assert from 'node:assert/strict'
import {serviceSearchMatches,ingressSearchMatches,searchTerms} from '../src/utils/resourceSearch.ts'
import {groupResourceEntries,resourceEntry,resourceGroupMatches} from '../src/utils/resourceEntries.ts'
import {previewConnections} from '../src/utils/directoryEntries.ts'

const service={name:'shopapp-api',type:'NodePort',clusterIP:'10.43.1.20',externalIPs:['203.0.113.20'],ports:['http 80→8080','dubbo 20880'],portDetails:[{name:'http',port:80,targetPort:8080,nodePort:30888,protocol:'TCP'},{name:'dubbo',port:20880,targetPort:'rpc',nodePort:31818,protocol:'TCP'}],nodeAddresses:['192.0.2.237','fd00::237'],workloads:['Deployment/shopapp-api'],readyEndpoints:1,totalEndpoints:1}

test('network search covers all NodePorts, target ports and copied endpoint formats',()=>{
 for(const q of ['30888',':30888','３１８１８','NodePort 31818 test-b','8080','dubbo','rpc','10.43.1.20','shopapp-api.test-b.svc.cluster.local','192.0.2.237:31818','http://192.0.2.237:30888/health','dubbo://192.0.2.237:31818','[fd00::237]:30888','http://[fd00::237]:30888/','10.43.1.20:80','203.0.113.20:80','商城 test-b 31818'])assert.equal(serviceSearchMatches(service,'test-b',q,'Gold 商城'),true,q)
 for(const q of ['dev 30888',':30889','192.0.2.999:30888','192.0.2.237:8080','10.43.1.20:30888'])assert.equal(serviceSearchMatches(service,'test-b',q),false,q)
 assert.equal(service.portDetails.length,2)
})

test('legacy service metadata and empty queries still work without fabricated NodePort matches',()=>{
 const old={...service,portDetails:undefined,nodeAddresses:undefined}
 for(const q of ['shopapp-api','test-b 8080',''])assert.equal(serviceSearchMatches(old,'test-b',q),true,q)
 assert.equal(serviceSearchMatches(old,'test-b','30888'),false)
 assert.deepEqual(searchTerms('　ＴＥＳＴ－Ｂ　３１８１８ 31818'),['test-b','31818'])
})

test('ingress search indexes rule paths and backend service rather than only host names',()=>{
 const ingress={name:'gateway',hosts:['api.example.com'],tls:true,rules:[{host:'api.example.com',path:'/course',backendSvc:'course-api',backendPort:'8080'}]}
 for(const q of ['dev course-api','8080','https://api.example.com/course','/course'])assert.equal(ingressSearchMatches(ingress,'dev',q),true,q)
 assert.equal(ingressSearchMatches(ingress,'dev','test-b course-api'),false)
})

test('directory searches find client ports even when a web URL is pasted and keep other endpoints',()=>{
 const entries=[30888,31818].map((nodePort,i)=>resourceEntry({name:'shopapp-api',namespace:'test-b',group:'backend',accessType:'nodeport',workloads:['Deployment/shopapp-api'],nodePort,servicePort:i?20880:80},'test-b','http://192.0.2.237:'+nodePort,0,{ports:service.ports}))
 const group=groupResourceEntries(entries)[0],before=JSON.stringify(group)
 for(const q of ['31818',':31818','http://192.0.2.237:31818/','dubbo://192.0.2.237:31818','NodePort test-b 31818'])assert.equal(resourceGroupMatches(group,q),true,q)
 for(const q of ['31818','http://192.0.2.237:31818/'])assert.equal(previewConnections(group,q)[0].nodePort,31818,q)
 assert.equal(resourceGroupMatches(group,'dev 31818'),false)
 assert.equal(JSON.stringify(group),before)
})
