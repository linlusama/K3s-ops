import { test } from 'node:test'
import assert from 'node:assert/strict'
import { resolveBusiness, relatedBusiness, summarizeBusinesses, pageWindow } from '../src/utils/business.ts'

test('catalog ownership wins; shared registry names do not determine ownership',()=>{
 assert.equal(resolveBusiness({businessGroup:'common',jenkinsJob:'COURSEAPP/job'},'courseapp-sys'),'common')
 assert.equal(resolveBusiness({jenkinsJob:'COURSEAPP/test-b-aui-k8s'},'aui-appserver'),'cyan')
 assert.equal(resolveBusiness({jenkinsJob:'educhain/TEST-EDUCHAIN-CUI-BE-K8S'},'cui-edu-chat'),'educhain')
 assert.equal(resolveBusiness(undefined,'redis-shopapp'),'middleware')
 assert.equal(resolveBusiness(undefined,'xxl-job-admin'),'middleware')
 assert.equal(resolveBusiness(undefined,'xxl-job-admin-headless'),'middleware')
 assert.equal(resolveBusiness({businessGroup:'common'},'xxl-job-test-b'),'common')
 assert.equal(resolveBusiness(undefined,'unrecognized-new-app'),'unassigned')
 for(const name of ['paddleocr-vl','tesseract-ocr'])assert.equal(resolveBusiness(undefined,name),'python')
 for(const name of ['memory-postgres','postgresql','redis-test-b'])assert.equal(resolveBusiness(undefined,name),'middleware')
 for(const name of ['skywalking-oap','skywalking-ui','prometheus'])assert.equal(resolveBusiness(undefined,name),'platform')
 assert.equal(resolveBusiness({businessGroup:'cyan'},'paddleocr-vl'),'cyan')
 assert.equal(resolveBusiness({jenkinsJob:'Public/test-user-center-k8s'},'user-center'),'common')
})
test('service and task ownership follow exact namespace and workload references',()=>{
 const entries=[{namespace:'test-b',kind:'deployment',name:'api',businessGroup:'cyan'},{namespace:'test-a',kind:'deployment',name:'api',businessGroup:'gold'},{namespace:'test-b',kind:'deployment',name:'api-v2',businessGroup:'red'}]
 assert.equal(relatedBusiness(entries,'test-b',['deployment/api']),'cyan')
 assert.equal(relatedBusiness(entries,'test-a',['deployment/api']),'gold')
 assert.equal(relatedBusiness(entries,'test-b',['deployment/api-v2']),'red')
 assert.equal(relatedBusiness(entries,'test-b',['deployment/api','deployment/api-v2']),'common')
 assert.equal(relatedBusiness(entries,'test-b',['deployment/api-unknown']),'unassigned')
})
test('group summaries preserve all records, unknown groups and attention counts',()=>{
 const rows=[{group:'cyan',bad:true,linked:true},{group:'cyan',bad:false,linked:true},{group:'common',bad:false,linked:false},{group:'unassigned',bad:true,linked:false}]
 const s=summarizeBusinesses(rows,r=>r.group,r=>r.bad,r=>r.linked)
 assert.equal(s.reduce((n,g)=>n+g.count,0),rows.length)
 assert.deepEqual(s.find(g=>g.id==='cyan'),{id:'cyan',count:2,attention:1,linked:2})
 assert.equal(s.find(g=>g.id==='unassigned').count,1)
})
test('pagination covers every result once and clamps after filtering',()=>{
 const rows=Array.from({length:105},(_,i)=>i)
 assert.deepEqual(Array.from({length:6},(_,i)=>pageWindow(rows,i+1).items).flat(),rows)
 assert.equal(pageWindow(rows,99).page,6)
 assert.deepEqual(pageWindow(rows.slice(0,4),6).items,[0,1,2,3])
 assert.deepEqual(pageWindow([],9),{items:[],page:1,pages:1,start:0,end:0})
})
