import { test } from 'node:test'
import assert from 'node:assert/strict'
import { effectScope, ref } from 'vue'
import { useLatestResult } from '../src/composables/useLatestResult.ts'
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return{promise,resolve,reject}}
test('changing review inputs invalidates approval synchronously',async()=>{
 const scope=effectScope(),input=ref('replicas=2'),review=scope.run(()=>useLatestResult(()=>input.value))
 await review.run(async()=>({allowed:true}));assert.equal(review.data.value.allowed,true)
 input.value='replicas=3';assert.equal(review.data.value,null)
 scope.stop()
})
test('a late preflight cannot approve changed configuration or overwrite a newer result',async()=>{
 const scope=effectScope(),input=ref('old'),review=scope.run(()=>useLatestResult(()=>input.value)),old=deferred()
 const pending=review.run(()=>old.promise)
 input.value='new';await review.run(async()=>({allowed:false}))
 old.resolve({allowed:true});await pending
 assert.equal(review.data.value.allowed,false);assert.equal(review.loading.value,false)
 scope.stop()
})
test('closing a form and disposal discard late results and errors',async()=>{
 const scope=effectScope(),input=ref(true),review=scope.run(()=>useLatestResult(()=>input.value)),old=deferred()
 const pending=review.run(()=>old.promise);input.value=false;old.reject(new Error('obsolete'));await pending
 assert.equal(review.data.value,null);assert.equal(review.loading.value,false)
 const next=deferred(),later=review.run(()=>next.promise);scope.stop();next.resolve({allowed:true});await later
 assert.equal(review.data.value,null)
})
test('current errors release loading and allow another preview',async()=>{
 const scope=effectScope(),review=scope.run(()=>useLatestResult(()=>''))
 await assert.rejects(()=>review.run(async()=>{throw new Error('offline')}),/offline/)
 assert.equal(review.loading.value,false);assert.equal(review.data.value,null)
 await review.run(async()=>({allowed:true}));assert.equal(review.data.value.allowed,true);scope.stop()
})
