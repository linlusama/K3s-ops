import { test } from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
// Bundle the store with a fake API: these checks cannot trigger a real build.
const bundle=await build({stdin:{contents:"export * from './src/stores/releases.ts'; export {createPinia,setActivePinia} from 'pinia'",resolveDir:fileURLToPath(new URL('../',import.meta.url)),loader:'ts'},bundle:true,write:false,format:'esm',platform:'node',plugins:[{name:'mock-jenkins',setup(b){b.onResolve({filter:/api\/endpoints$/},()=>({path:'jenkins-stub',namespace:'test'}));b.onLoad({filter:/.*/,namespace:'test'},()=>({contents:'export const jenkinsApi={trigger:(...a)=>globalThis.mockJenkins.trigger(...a),releaseStatus:(...a)=>globalThis.mockJenkins.releaseStatus(...a)}',loader:'js'}))}}]})
const {useReleaseStore,createPinia,setActivePinia,releaseStages}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].text).toString('base64'))
const memory=new Map();globalThis.sessionStorage={getItem:k=>memory.get(k)||null,setItem:(k,v)=>memory.set(k,v),removeItem:k=>memory.delete(k)}
const settle=()=>new Promise(resolve=>setImmediate(resolve))
test('release tracking survives view changes and restores without saving sensitive parameters',async()=>{
  memory.clear();setActivePinia(createPinia());let calls=0
  globalThis.mockJenkins={trigger:async(job,params,reason)=>{calls++;assert.equal(reason,'修复配置');assert.equal(params.PASSWORD,'do-not-persist');return{queueUrl:'http://jenkins/queue/item/7/'}},releaseStatus:async()=>({job:'TEAM/app',phase:'queued'})}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{TEST_ENV:'test-b',PASSWORD:'do-not-persist'},'修复配置');await settle()
  assert.equal(store.active.length,1);assert.equal(useReleaseStore().active.length,1)
  await assert.rejects(()=>store.trigger('app','TEAM/app',{},'duplicate'),/仍在执行/);assert.equal(calls,1)
  assert.ok(![...memory.values()].join('').includes('do-not-persist'))
  setActivePinia(createPinia());const restored=useReleaseStore();assert.equal(restored.active.length,1)
  let polls=0;globalThis.mockJenkins.releaseStatus=async()=>{polls++;return{job:'TEAM/app',phase:'success',number:12}}
  await restored.poll();assert.equal(restored.active.length,0);assert.equal(restored.records[0].number,12)
  await restored.poll();assert.equal(polls,1)
})
test('failed submission is not represented as a queued or successful operation',async()=>{
  memory.clear();setActivePinia(createPinia());globalThis.mockJenkins={trigger:async()=>{throw new Error('denied')},releaseStatus:async()=>{throw new Error('unexpected')}}
  const store=useReleaseStore();await assert.rejects(()=>store.trigger('app','TEAM/app',{},'test'),/denied/);assert.equal(store.records.length,0)
})
test('transient polling failure retains task and reports uncertainty',async()=>{
  memory.clear();setActivePinia(createPinia());globalThis.mockJenkins={trigger:async()=>({queueUrl:'http://jenkins/queue/1'}),releaseStatus:async()=>{throw new Error('offline')}}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test');await settle();assert.equal(store.active.length,1);assert.match(store.records[0].error,/无法获取/)
})

test('logout clears tracking and an outstanding poll cannot restore it',async()=>{
  memory.clear();setActivePinia(createPinia());let finish
  globalThis.mockJenkins={trigger:async()=>({queueUrl:'http://jenkins/queue/2'}),releaseStatus:()=>new Promise(resolve=>finish=resolve)}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test');assert.equal(store.active.length,1)
  store.reset();finish({job:'TEAM/app',phase:'building',number:13});await settle()
  assert.equal(store.records.length,0);assert.equal(memory.size,0)
})

for(const [name,crypto] of [['HTTP without randomUUID',{}],['without Web Crypto',undefined],['UUID implementation throws',{randomUUID(){throw new Error('unavailable')}}]]){
  test(`accepted release remains tracked ${name}`,async t=>{
    const descriptor=Object.getOwnPropertyDescriptor(globalThis,'crypto')
    Object.defineProperty(globalThis,'crypto',{configurable:true,value:crypto})
    t.after(()=>descriptor?Object.defineProperty(globalThis,'crypto',descriptor):delete globalThis.crypto)
    memory.clear();setActivePinia(createPinia());let calls=0
    globalThis.mockJenkins={trigger:async()=>{calls++;return{queueUrl:'http://jenkins/queue/item/41/'}},releaseStatus:async()=>({job:'TEAM/app',phase:'queued'})}
    const store=useReleaseStore()
    const record=await store.trigger('app','TEAM/app',{TEST_ENV:'test-b'},'修复发布跟踪')
    await settle()
    assert.equal(record.queueUrl,'http://jenkins/queue/item/41/')
    assert.equal(store.active.length,1);assert.ok(record.id)
    await assert.rejects(()=>store.trigger('app','TEAM/app',{},'duplicate'),/仍在执行/)
    assert.equal(calls,1)
    setActivePinia(createPinia());const restored=useReleaseStore()
    assert.equal(restored.active[0].id,record.id)
    globalThis.mockJenkins.releaseStatus=async()=>({job:'TEAM/app',phase:'building',number:42})
    await restored.poll();assert.equal(restored.records[0].number,42)
  })
}

test('concurrent clicks send exactly one release request',async()=>{
  memory.clear();setActivePinia(createPinia());let finish,calls=0
  globalThis.mockJenkins={trigger:()=>{calls++;return new Promise(resolve=>finish=resolve)},releaseStatus:async()=>({job:'TEAM/app',phase:'queued'})}
  const store=useReleaseStore(),pending=store.trigger('app','TEAM/app',{},'test')
  await assert.rejects(()=>store.trigger('app','TEAM/app',{},'duplicate'),/仍在执行/)
  finish({queueUrl:'http://jenkins/queue/item/42/'});await pending;await settle()
  assert.equal(calls,1);assert.equal(store.active.length,1)
})

test('storage denial after acceptance keeps in-memory tracking and duplicate guard',async t=>{
  memory.clear();setActivePinia(createPinia())
  t.mock.method(globalThis.sessionStorage,'setItem',()=>{throw new Error('quota')})
  let calls=0
  globalThis.mockJenkins={trigger:async()=>{calls++;return{queueUrl:'http://jenkins/queue/item/43/'}},releaseStatus:async()=>({job:'TEAM/app',phase:'queued'})}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test');await settle()
  assert.equal(store.active.length,1)
  await assert.rejects(()=>store.trigger('app','TEAM/app',{},'duplicate'),/仍在执行/);assert.equal(calls,1)
})

test('tracking IDs stay distinct across simultaneous jobs and restored state',async t=>{
  memory.clear();setActivePinia(createPinia());t.mock.method(Date,'now',()=>1791536400000)
  globalThis.mockJenkins={trigger:async job=>({queueUrl:'http://jenkins/queue/'+job}),releaseStatus:async job=>({job,phase:'queued'})}
  const store=useReleaseStore()
  await Promise.all(['one','two'].map(job=>store.trigger(job,'TEAM/'+job,{},'test')));await settle()
  setActivePinia(createPinia());const restored=useReleaseStore()
  await restored.trigger('three','TEAM/three',{},'test');await settle()
  assert.equal(new Set(restored.records.map(r=>r.id)).size,3)
})

test('local initialization failure cannot submit a release',async t=>{
  memory.clear();setActivePinia(createPinia());let calls=0
  t.mock.method(Date,'now',()=>{throw new Error('local initialization failed')})
  globalThis.mockJenkins={trigger:async()=>{calls++;return{queueUrl:'unexpected'}},releaseStatus:async()=>({phase:'queued'})}
  const store=useReleaseStore()
  await assert.rejects(()=>store.trigger('app','TEAM/app',{},'test'),/local initialization failed/)
  assert.equal(calls,0);assert.equal(store.records.length,0)
})

test('accepted submission after logout explicitly reports acceptance without restoring the session',async()=>{
  memory.clear();setActivePinia(createPinia());let finish
  globalThis.mockJenkins={trigger:()=>new Promise(resolve=>finish=resolve),releaseStatus:async()=>({phase:'queued'})}
  const store=useReleaseStore(),pending=store.trigger('app','TEAM/app',{},'test')
  store.reset();finish({queueUrl:'http://jenkins/queue/item/44/'})
  await assert.rejects(()=>pending,/Jenkins 已受理发布.*勿重复提交/)
  assert.equal(store.records.length,0);assert.equal(memory.size,0)
})

test('fixed-environment jobs retain catalog namespace without injecting build parameters',async()=>{
  memory.clear();setActivePinia(createPinia())
  globalThis.mockJenkins={trigger:async(job,params)=>{assert.deepEqual(params,{ACTION:'BUILD_AND_DEPLOY'});return{queueUrl:'/queue/45'}},releaseStatus:async job=>({job,phase:'queued'})}
  const store=useReleaseStore(),record=await store.trigger('app','TEAM/app',{ACTION:'BUILD_AND_DEPLOY'},'test','test-b')
  assert.equal(record.namespace,'test-b');await settle()
})

test('restored expired queue recovers the exact build and finishes polling',async()=>{
  memory.clear();setActivePinia(createPinia())
  globalThis.mockJenkins={trigger:async()=>({queueUrl:'/queue/item/1478/'}),releaseStatus:async()=>({job:'TEAM/app',phase:'unknown',detail:'Queue unavailable'})}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test');await settle()
  assert.equal(store.records[0].number,0)
  setActivePinia(createPinia());const restored=useReleaseStore()
  globalThis.mockJenkins.releaseStatus=async(job,queue,number)=>{
    assert.equal(queue,'/queue/item/1478/');assert.equal(number,0)
    return{job,phase:'success',number:11}
  }
  await restored.poll();assert.equal(restored.records[0].number,11);assert.equal(restored.active.length,0)
})

test('build number persists through unknown status and is used by the next poll',async()=>{
  memory.clear();setActivePinia(createPinia())
  globalThis.mockJenkins={trigger:async()=>({queueUrl:'/queue/item/1478/'}),releaseStatus:async()=>({job:'TEAM/app',phase:'unknown',number:11})}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test');await settle()
  globalThis.mockJenkins.releaseStatus=async(job,queue,number)=>{
    assert.equal(number,11);return {job,phase:'failure',number:11}
  }
  await store.poll();assert.equal(store.records[0].status.phase,'failure');assert.equal(store.active.length,0)
})

test('recovered completion shows both stages finished, while unknown retains the known build',()=>{
  const base={number:11,status:{phase:'success',detail:'Build finished'}}
  assert.deepEqual(releaseStages(base).map(s=>s.state),['succeeded','succeeded'])
  const pending=releaseStages({...base,status:{phase:'unknown',detail:'Connection interrupted'}})
  assert.deepEqual(pending.map(s=>s.state),['succeeded','unknown'])
  assert.equal(pending[1].detail,'Connection interrupted')
  assert.deepEqual(releaseStages({number:0,status:{phase:'aborted'}}).map(s=>s.state),['cancelled','cancelled'])
})

test('manual refresh and automatic polling cannot issue concurrent requests',async()=>{
  memory.clear();setActivePinia(createPinia());let finish,calls=0
  globalThis.mockJenkins={trigger:async()=>({queueUrl:'/queue/item/1478/'}),releaseStatus:()=>{calls++;return new Promise(resolve=>finish=resolve)}}
  const store=useReleaseStore();await store.trigger('app','TEAM/app',{},'test')
  assert.equal(store.polling,true);await store.poll();assert.equal(calls,1)
  finish({job:'TEAM/app',phase:'success',number:11});await settle();assert.equal(store.polling,false)
})


test('server history restores across sessions and logout cannot reintroduce a late response',async()=>{
  memory.clear();setActivePinia(createPinia())
  const savedFetch=globalThis.fetch, savedStorage=globalThis.localStorage
  globalThis.localStorage={getItem:()=>null}
  const row={id:'server-record',app:'app',job:'TEAM/app',executionJob:'rollback-job',namespace:'test-b',mode:'rollback',actor:'admin',reason:'restore',createdAt:new Date().toISOString(),queueUrl:'/queue/item/1/',number:7,status:{job:'TEAM/app',phase:'verifying'},before:[],after:[]}
  globalThis.fetch=async()=>({ok:true,status:200,json:async()=>({data:[row]})})
  try{
    let store=useReleaseStore();await store.poll();assert.equal(store.active.length,1);assert.equal(store.records[0].id,'server-record')
    assert.ok(![...memory.values()].join('').includes('server-record'))
    setActivePinia(createPinia());store=useReleaseStore();await store.poll();assert.equal(store.records[0].mode,'rollback')
    let finish;globalThis.fetch=()=>new Promise(resolve=>finish=resolve)
    const pending=store.poll();store.reset();finish({ok:true,status:200,json:async()=>({data:[row]})});await pending;assert.equal(store.records.length,0)
  }finally{globalThis.fetch=savedFetch;globalThis.localStorage=savedStorage}
})

test('transport retry reuses the operation key and server records never become session-only',async()=>{
 memory.clear();setActivePinia(createPinia());let key,calls=0
 globalThis.mockJenkins={trigger:async(job,params,reason,id)=>{calls++;if(calls===1){key=id;throw Error('network')};assert.equal(id,key);return {id,app:'app',job,mode:'deploy',queueUrl:'/queue/item/1/',namespace:'test-b',createdAt:new Date().toISOString(),number:0,status:{job,phase:'queued'},before:[],after:[]}},releaseStatus:async()=>{throw Error('must use durable API')}}
 const store=useReleaseStore();await assert.rejects(()=>store.trigger('app','TEAM/app',{},'test'))
 await store.trigger('app','TEAM/app',{},'test');await settle();assert.equal(store.records[0].id,key);assert.equal(store.records[0].mode,'deploy')
})

test('cancel confirmation survives an older poll response and immediately permits republish',async()=>{
 memory.clear();setActivePinia(createPinia())
 const savedFetch=globalThis.fetch,savedStorage=globalThis.localStorage
 globalThis.localStorage={getItem:()=>null}
 const row={id:'cancel-republish-record',app:'app',job:'TEAM/app',executionJob:'TEAM/app',namespace:'dev',mode:'deploy',createdAt:new Date().toISOString(),queueUrl:'/queue/item/91/',number:4,status:{job:'TEAM/app',phase:'building'},before:[],after:[]}
 let finishPoll
 globalThis.fetch=path=>path.endsWith('/cancel')?Promise.resolve({ok:true,status:200,json:async()=>({data:{...row,status:{job:'TEAM/app',phase:'aborted'}}})}):new Promise(resolve=>finishPoll=resolve)
 try{
  const store=useReleaseStore();store.accept(row)
  const pending=store.poll();await store.cancel(row.id)
  finishPoll({ok:true,status:200,json:async()=>({data:[row]})});await pending
  assert.equal(store.records[0].status.phase,'aborted');assert.equal(store.active.length,0)
  globalThis.fetch=async()=>({ok:true,status:200,json:async()=>({data:[]})})
  globalThis.mockJenkins={trigger:async()=>({queueUrl:'/queue/item/92/'}),releaseStatus:async()=>({job:row.job,phase:'queued'})}
  await store.trigger('app',row.job,{},'fix and republish');await settle()
  assert.equal(store.active.length,1)
 }finally{globalThis.fetch=savedFetch;globalThis.localStorage=savedStorage}
})

test('cancelling remains active until Jenkins stop is confirmed, including restored server history',async()=>{
 memory.clear();setActivePinia(createPinia())
 const savedFetch=globalThis.fetch,savedStorage=globalThis.localStorage
 globalThis.localStorage={getItem:()=>null}
 const row={id:'still-cancelling',app:'app',job:'TEAM/app',mode:'deploy',namespace:'dev',queueUrl:'/queue/item/91/',number:4,createdAt:new Date().toISOString(),status:{job:'TEAM/app',phase:'cancelling'}}
 globalThis.fetch=async()=>({ok:true,status:200,json:async()=>({data:[row]})})
 try{const store=useReleaseStore();await store.poll();assert.equal(store.active.length,1);await assert.rejects(()=>store.trigger('app',row.job,{},'duplicate'),/仍在执行/)}
 finally{globalThis.fetch=savedFetch;globalThis.localStorage=savedStorage}
})

test('logout prevents late cancellation responses from restoring a former session',async()=>{
 memory.clear();setActivePinia(createPinia())
 const savedFetch=globalThis.fetch,savedStorage=globalThis.localStorage;globalThis.localStorage={getItem:()=>null}
 let finish;globalThis.fetch=()=>new Promise(resolve=>finish=resolve)
 try{const store=useReleaseStore(),pending=store.cancel('cancel-after-logout');store.reset();finish({ok:true,status:200,json:async()=>({data:{id:'cancel-after-logout',mode:'deploy',status:{phase:'aborted'}}})});await pending;assert.equal(store.records.length,0)}
 finally{globalThis.fetch=savedFetch;globalThis.localStorage=savedStorage}
})
