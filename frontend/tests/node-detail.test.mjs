import {test} from 'node:test'
import assert from 'node:assert/strict'
import {useNodeDetail} from '../src/composables/useNodeDetail.ts'
const node=name=>({name,roles:['worker'],pods:[],unschedulable:false})
const deferred=()=>{let resolve;const promise=new Promise(r=>resolve=r);return{promise,resolve}}

test('node without operation history remains usable when legacy API returns null',async()=>{
 const state=useNodeDetail({node:async()=>({...node('worker'),pods:null,roles:null}),assets:async()=>null})
 await state.open('worker')
 assert.equal(state.detail.value.name,'worker')
 assert.deepEqual(state.assets.value,[])
 assert.deepEqual(state.detail.value.pods,[])
 assert.deepEqual(state.detail.value.roles,[])
 assert.equal(state.loading.value,false)
 state.close();assert.equal(state.name.value,'');assert.equal(state.detail.value,null)
})
test('history failure preserves node details and distinguishes failure from no history',async()=>{
 const state=useNodeDetail({node:async()=>node('worker'),assets:async()=>{throw Error('offline')}})
 await state.open('worker')
 assert.equal(state.detail.value.name,'worker')
 assert.match(state.assetsError.value,/offline/)
 assert.equal(state.assetsLoading.value,false)
})
test('detail failure is visible and can be retried and closed',async()=>{
 let failed=true
 const state=useNodeDetail({node:async()=>{if(failed)throw Error('not found');return node('worker')},assets:async()=>[]})
 await state.open('worker');assert.match(state.error.value,/not found/);assert.equal(state.loading.value,false)
 failed=false;await state.open('worker');assert.equal(state.error.value,'');assert.equal(state.detail.value.name,'worker')
 state.close();assert.equal(state.name.value,'')
})
test('late detail response cannot reopen a closed drawer or overwrite a different node',async()=>{
 const first=deferred(),second=deferred()
 const state=useNodeDetail({node:n=>n==='first'?first.promise:second.promise,assets:async()=>[]})
 const a=state.open('first'),b=state.open('second')
 second.resolve(node('second'));await b;first.resolve(node('first'));await a
 assert.equal(state.detail.value.name,'second')
 const pending=deferred();const closed=useNodeDetail({node:()=>pending.promise,assets:async()=>[]})
 const c=closed.open('closed');closed.close();pending.resolve(node('closed'));await c
 assert.equal(closed.detail.value,null);assert.equal(closed.name.value,'')
})
test('late history from a previous node cannot replace the selected node history',async()=>{
 const history=deferred(),started=deferred()
 const state=useNodeDetail({node:async n=>node(n),assets:n=>{if(n==='first'){started.resolve();return history.promise}return Promise.resolve([{node:n,event:'cordon'}])}})
 const a=state.open('first');await started.promise;await state.open('second')
 history.resolve(null);await a
 assert.equal(state.assets.value[0].node,'second')
})
