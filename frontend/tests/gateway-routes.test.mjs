import {test} from 'node:test'
import assert from 'node:assert/strict'
import {gatewayEditDraft} from '../src/utils/gatewayRoutes.ts'

const route=(changes={})=>({name:'gold-gateway',editable:true,deletable:false,source:'应用发布流水线',jenkinsJob:'SHOPAPP/DEV-GATEWAY-BE-K8S',spec:{name:'gold-gateway',business:'gold',class:'traefik',host:'api.dev.example.com',tlsSecret:'gateway-cert',paths:[{path:'/api',pathType:'Prefix',service:'gateway',port:'http'}],uid:'original-uid',version:'1',reason:'historical'},...changes})
test('edit uses current version and retains routing, named ports, TLS and immutable identity',()=>{
 const requested=route(),latest=route({spec:{...requested.spec,version:'4'}})
 const draft=gatewayEditDraft([latest],requested)
 assert.equal(draft.spec.version,'4');assert.equal(draft.spec.uid,'original-uid');assert.equal(draft.spec.reason,'')
 assert.equal(draft.spec.tlsSecret,'gateway-cert');assert.equal(draft.spec.paths[0].port,'http')
 draft.spec.host='edited.example.com';draft.spec.paths[0].service='other'
 assert.equal(latest.spec.host,'api.dev.example.com');assert.equal(latest.spec.paths[0].service,'gateway')
})
test('replaced, out-of-scope or unsupported routes cannot reuse a stale details object',()=>{
 const requested=route()
 assert.throws(()=>gatewayEditDraft([],requested),/刷新/)
 assert.throws(()=>gatewayEditDraft([route({spec:{...requested.spec,uid:'replacement-uid'}})],requested),/刷新/)
 assert.throws(()=>gatewayEditDraft([route({editable:false,readOnlyReason:'受控制器管理'})],requested),/受控制器管理/)
})
