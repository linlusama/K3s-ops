import {test} from 'node:test'
import assert from 'node:assert/strict'
import {publishSettingsDraft,normalizePublishAccess,publishSettingChanges} from '../src/utils/publishSettings.ts'
const settings={source:'git',gitUrl:'https://git.test/gold/template.git',gitBranch:'release',buildTemplate:'dockerfile',buildContext:'.',dockerfile:'Dockerfile',artifactPath:'',action:'BUILD_AND_DEPLOY',image:'',service:true,exposure:'both',ingressHost:'api.dev.example.com',ingressPath:'/',ingressClass:'traefik',tlsSecret:'app-cert'}
test('editing build settings retains access fields and does not mutate the original',()=>{
 const draft=publishSettingsDraft(settings);draft.buildTemplate='maven21';draft.artifactPath='service/target/*.jar'
 assert.equal(settings.buildTemplate,'dockerfile');assert.equal(draft.tlsSecret,'app-cert')
 assert.deepEqual(publishSettingChanges(settings,draft).map(c=>c.label),['构建方式','Jar 产物路径'])
})
test('switching exposure removes unused Ingress inputs and external access requires Service',()=>{
 const internal=normalizePublishAccess({...settings,exposure:'internal'});assert.equal(internal.ingressHost,'');assert.equal(internal.ingressClass,'');assert.equal(internal.tlsSecret,'')
 const external=normalizePublishAccess({...settings,service:false});assert.equal(external.service,true);assert.equal(external.ingressHost,settings.ingressHost)
 assert.equal(settings.tlsSecret,'app-cert')
})

test('runtime changes are included in publish review without exposing literal environment values',()=>{
 const runtime={replicas:1,port:8080,cpuRequest:'100m',cpuLimit:'500m',memoryRequest:'128Mi',memoryLimit:'512Mi',env:[{name:'TOKEN',source:'value',value:'private-token',resource:'',key:''}],imagePullSecrets:[],readinessMode:'none',readinessPath:'',storageSize:'',storageClass:''}
 const before={...settings,runtime},after=publishSettingsDraft(before)
 after.runtime.replicas=2;after.runtime.port=9090;after.runtime.env[0].value='private-new-token';after.runtime.env.push({name:'CONFIG',source:'configmap',resource:'app',key:'value',value:''})
 const changes=publishSettingChanges(before,after)
 assert.ok(changes.some(c=>c.label==='副本数量'));assert.ok(changes.some(c=>c.label==='容器端口'));assert.ok(changes.some(c=>c.label==='环境变量 TOKEN'))
 assert.ok(!JSON.stringify(changes).includes('private-token'));assert.ok(!JSON.stringify(changes).includes('private-new-token'))
 assert.equal(before.runtime.replicas,1)
})
