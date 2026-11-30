import { test } from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { fileURLToPath } from 'node:url'
const bundle=await build({stdin:{contents:"export {useAuthStore} from './src/stores/auth.ts'; export {createPinia,setActivePinia} from 'pinia'",resolveDir:fileURLToPath(new URL('../',import.meta.url)),loader:'ts'},bundle:true,write:false,format:'esm',platform:'node',plugins:[{name:'mock-auth',setup(b){b.onResolve({filter:/api\/endpoints$/},()=>({path:'auth-stub',namespace:'test'}));b.onLoad({filter:/.*/,namespace:'test'},()=>({contents:'export const authApi={login:(...a)=>globalThis.mockAuth.login(...a),me:()=>globalThis.mockAuth.me(),logout:()=>globalThis.mockAuth.logout()}',loader:'js'}))}}]})
const {useAuthStore,createPinia,setActivePinia}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].text).toString('base64'))
const memory=new Map();Object.defineProperty(globalThis,'localStorage',{configurable:true,value:{getItem:k=>memory.get(k)||null,setItem:(k,v)=>memory.set(k,v),removeItem:k=>memory.delete(k)}})
const identity=(permissions,role='custom')=>({token:'test-token',username:'member',role,roleName:'自定义角色',permissions})
test('effective server permissions replace hardcoded roles and choose an allowed landing page',async()=>{
 memory.clear();setActivePinia(createPinia());globalThis.mockAuth={login:async()=>identity(['page.nodes']),me:async()=>identity(['page.applications','jenkins.read','jenkins.rollback']),logout:async()=>{}}
 const s=useAuthStore();await s.login('member','test');assert.equal(s.landing(),'/nodes');assert.equal(s.can('node.write'),false)
 await s.restore(true);assert.equal(s.can('page.nodes'),false);assert.equal(s.can('jenkins.rollback'),true);assert.equal(s.can('jenkins.trigger'),false);assert.equal(s.landing(),'/applications')
 globalThis.mockAuth.me=async()=>identity([],'admin');await s.restore(true);assert.equal(s.can('access.manage'),false);assert.equal(s.landing(),'/forbidden')
})
test('concurrent identity refresh is deduplicated and a late response cannot restore logout privileges',async()=>{
 memory.set('k3sops_token','test-token');setActivePinia(createPinia());let finish,calls=0;globalThis.mockAuth={me:()=>{calls++;return new Promise(r=>finish=r)},logout:async()=>{}}
 const s=useAuthStore(),a=s.restore(true),b=s.restore(true);assert.equal(calls,1);await s.logout();finish(identity(['page.access','access.manage'],'admin'));await Promise.all([a,b]);assert.equal(s.can('access.manage'),false);assert.equal(s.loggedIn,false);assert.equal(memory.size,0)
})

test('scope refresh changes cache identity even when page permissions are unchanged',async()=>{
 memory.clear();setActivePinia(createPinia());let scope={allBusinesses:false,businesses:['cyan'],allNamespaces:false,namespaces:['test-b']}
 globalThis.mockAuth={login:async()=>({...identity(['page.applications']),scope}),me:async()=>({...identity(['page.applications']),scope}),logout:async()=>{}}
 const s=useAuthStore();await s.login('member','test');assert.equal(s.restricted,true);const old=s.accessKey
 scope={...scope,businesses:['gold']};await s.restore(true);assert.notEqual(s.accessKey,old);assert.deepEqual([...s.dataScope.businesses],['gold'])
 await s.logout();assert.equal(s.dataScope,null);assert.equal(s.restricted,false)
})
test('a transient identity refresh failure preserves permissions and recovers without login',async()=>{
 memory.clear();setActivePinia(createPinia());globalThis.mockAuth={login:async()=>identity(['page.applications']),me:async()=>{throw Error('service restarting')},logout:async()=>{}}
 const s=useAuthStore();await s.login('member','test');const key=s.accessKey
 await assert.rejects(s.restore(true));assert.equal(s.loggedIn,true);assert.equal(s.can('page.applications'),true);assert.equal(s.accessKey,key);assert.equal(memory.get('k3sops_token'),'test-token');assert.match(s.restoreError,/restarting/)
 globalThis.mockAuth.me=async()=>identity(['page.applications']);await s.restore(true);assert.equal(s.restoreError,'');assert.equal(s.loggedIn,true)
})
test('logout failure retains the current identity until server-side revocation succeeds',async()=>{
 memory.clear();setActivePinia(createPinia());globalThis.mockAuth={login:async()=>identity(['page.applications']),logout:async()=>{throw Error('temporary storage failure')}}
 const s=useAuthStore();await s.login('member','test');await assert.rejects(s.logout());assert.equal(s.loggedIn,true);assert.equal(s.can('page.applications'),true);assert.equal(memory.get('k3sops_token'),'test-token')
 globalThis.mockAuth.logout=async()=>{};await s.logout();assert.equal(s.loggedIn,false);assert.equal(memory.size,0)
})
test('a session created in another tab can restore a previously logged-out store',async()=>{
 memory.clear();setActivePinia(createPinia());globalThis.mockAuth={me:async()=>identity(['page.applications'])}
 const s=useAuthStore();assert.equal(s.loggedIn,false);memory.set('k3sops_token','other-tab-session');await s.restore(true);assert.equal(s.loggedIn,true);assert.equal(s.can('page.applications'),true)
})
test('identity restore preserves every assigned role and clears the set on logout',async()=>{
 memory.clear();setActivePinia(createPinia());let roles=['viewer','cyan-dev']
 globalThis.mockAuth={login:async()=>({...identity(['page.applications']),roles,roleName:'观察者 · 课程开发'}),me:async()=>({...identity(['page.applications']),roles,roleName:'观察者 · 课程开发'}),logout:async()=>{}}
 const s=useAuthStore();await s.login('member','test');assert.deepEqual([...s.roles],['cyan-dev','viewer']);assert.equal(s.roleName,'观察者 · 课程开发')
 const key=s.accessKey;roles=['cyan-dev','viewer'];await s.restore(true);assert.equal(s.accessKey,key)
 roles=['viewer'];await s.restore(true);assert.notEqual(s.accessKey,key);assert.deepEqual([...s.roles],['viewer'])
 await s.logout();assert.deepEqual([...s.roles],[])
})
