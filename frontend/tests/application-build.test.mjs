import {test} from 'node:test'
import assert from 'node:assert/strict'
import {applicationTypeDraft,appType,frontendDefaults,packageBuildCommand,templatesFor} from '../src/utils/applicationBuild.ts'
import {publishSettingChanges,publishSettingsDraft} from '../src/utils/publishSettings.ts'

test('explicit application type selects appropriate templates independently of its name',()=>{
 assert.equal(appType({applicationType:'backend',name:'some-fe',buildTemplate:'dockerfile'}),'backend')
 assert.deepEqual(templatesFor('frontend').map(v=>v.value),['node','dockerfile'])
 assert.ok(templatesFor('backend').every(v=>v.value!=='node'))
 assert.equal(appType({name:'some-web',buildTemplate:'maven21'}),'backend')
})

test('frontend defaults remove Spring binding, adjust standard port and preserve custom resources',()=>{
 const before={name:'portal',applicationType:'backend',buildTemplate:'maven21',port:8080,readinessPath:'',artifactPath:'server/target/*.jar',nacos:{profile:'dev-gold'},memoryLimit:'2Gi',env:[{name:'TZ',value:'Asia/Shanghai'}]}
 const after=applicationTypeDraft(before,'frontend')
 assert.equal(after.buildTemplate,'node');assert.equal(after.port,80);assert.equal(after.readinessPath,'/')
 assert.equal(after.nacos,undefined);assert.equal(after.artifactPath,'');assert.equal(after.memoryLimit,'2Gi')
 assert.equal(before.buildTemplate,'maven21');assert.equal(before.nacos.profile,'dev-gold')
 assert.equal(applicationTypeDraft({...before,port:9090,readinessPath:'/ready'},'frontend').port,9090)
 assert.equal(applicationTypeDraft({...before,port:9090,readinessPath:'/ready'},'frontend').readinessPath,'/ready')
})

test('custom frontend build values survive editing and appear in review',()=>{
 const before={applicationType:'frontend',frontend:frontendDefaults(),source:'git',buildTemplate:'node'}
 const after=publishSettingsDraft(before)
 after.frontend.buildCommand='npm run build -- --mode test-b'
 after.frontend.installCommand='npm install --legacy-peer-deps'
 after.frontend.outputDir='dist/build/h5'
 after.frontend.nodeVersion='20'
 assert.equal(before.frontend.buildCommand,'npm run build')
 assert.deepEqual(publishSettingChanges(before,after).map(v=>v.label),['Node 版本','依赖安装命令','前端构建命令','静态产物目录'])
 assert.equal(packageBuildCommand('pnpm'),'corepack pnpm build')
})
