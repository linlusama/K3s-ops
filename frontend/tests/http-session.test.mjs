import {test} from 'node:test'
import assert from 'node:assert/strict'
import {api,setToken,getToken,HttpError} from '../src/api/http.ts'
const memory=new Map()
globalThis.localStorage={getItem:k=>memory.get(k)||null,setItem:(k,v)=>memory.set(k,v),removeItem:k=>memory.delete(k)}
test('expired session clears the token and redirects back through login',async()=>{
 globalThis.location={pathname:'/nodes',search:'?name=worker',href:''}
 globalThis.fetch=async()=>new Response(JSON.stringify({error:{message:'会话过期'}}),{status:401})
 setToken('expired')
 await assert.rejects(api('/api/v1/clusters/k3s-main/nodes'),e=>e instanceof HttpError&&e.code===401)
 assert.equal(getToken(),'')
 assert.equal(location.href,'/login?redirect=%2Fnodes%3Fname%3Dworker')
})
test('login failure retains server explanation without redirect loop',async()=>{
 globalThis.location={pathname:'/login',search:'',href:''}
 globalThis.fetch=async()=>new Response(JSON.stringify({error:{message:'用户名或密码错误'}}),{status:401})
 await assert.rejects(api('/api/v1/auth/login'),/用户名或密码错误/)
 assert.equal(location.href,'')
})
test('temporary network and backend failures preserve the current session',async()=>{
 for(const kind of ['network',502,503]){
  globalThis.location={pathname:'/applications',search:'',href:''};setToken('active')
  globalThis.fetch=async()=>{if(kind==='network')throw Error('offline');return new Response(JSON.stringify({error:{message:'重启中'}}),{status:kind})}
  await assert.rejects(api('/api/v1/auth/me'))
  assert.equal(getToken(),'active');assert.equal(location.href,'')
 }
})
test('a stale unauthorized response cannot log out a newer session',async()=>{
 let finish;globalThis.location={pathname:'/applications',search:'',href:''};setToken('old')
 globalThis.fetch=()=>new Promise(resolve=>finish=resolve)
 const request=api('/api/v1/auth/me');setToken('new')
 finish(new Response(JSON.stringify({error:{message:'旧会话失效'}}),{status:401}))
 await assert.rejects(request);assert.equal(getToken(),'new');assert.equal(location.href,'')
})
test('an unsuccessful login does not invalidate another active session',async()=>{
 globalThis.location={pathname:'/login',search:'',href:''};setToken('existing')
 globalThis.fetch=async()=>new Response(JSON.stringify({error:{message:'用户名或密码错误'}}),{status:401})
 await assert.rejects(api('/api/v1/auth/login'));assert.equal(getToken(),'existing')
})
