import {test} from 'node:test'
import assert from 'node:assert/strict'
import {build} from 'esbuild'
import {fileURLToPath} from 'node:url'
const bundled=await build({stdin:{contents:"export {useBusinessStore} from './src/stores/business.ts';export {createPinia,setActivePinia} from 'pinia'",resolveDir:fileURLToPath(new URL('../',import.meta.url)),loader:'ts'},bundle:true,write:false,format:'esm',platform:'node',plugins:[{name:'mock-catalog',setup(b){b.onResolve({filter:/api\/endpoints$/},()=>({path:'catalog-stub',namespace:'test'}));b.onLoad({filter:/.*/,namespace:'test'},()=>({contents:'export const catalogApi={list:()=>globalThis.catalogRead()}',loader:'js'}))}}]})
const{useBusinessStore,createPinia,setActivePinia}=await import('data:text/javascript;base64,'+Buffer.from(bundled.outputFiles[0].text).toString('base64'))
test('refresh after reclassification cannot reuse or be overwritten by an older catalog request',async()=>{
 setActivePinia(createPinia());const requests=[];globalThis.catalogRead=()=>new Promise(resolve=>requests.push(resolve));const store=useBusinessStore(),old=store.load(),duplicate=store.load();assert.equal(requests.length,1)
 const fresh=store.load(true);assert.equal(requests.length,2)
 const row={namespace:'default',kind:'deployment',name:'api',businessGroup:'cyan'}
 requests[1]([row]);await fresh;assert.equal(store.group('default','deployment','api'),'cyan')
 requests[0]([{...row,businessGroup:'unassigned'}]);await Promise.all([old,duplicate]);assert.equal(store.group('default','deployment','api'),'cyan')
 store.reset();assert.equal(store.entries.length,0)
})
