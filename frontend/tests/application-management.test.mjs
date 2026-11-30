import {test} from 'node:test'
import assert from 'node:assert/strict'
import {applicationDisplayName,applicationMatches,applicationJobFinished} from '../src/utils/applicationManagement.ts'

const instance=ns=>({env:ns,ns,wl:{kind:'deployment',name:'cyan-org'}})
const group={name:'cyan-org',instances:[instance('dev')]}
const catalog={'dev/deployment/cyan-org':{displayName:'课程机构端'}}
test('business display name changes presentation without changing the resource identity',()=>{
 assert.equal(applicationDisplayName(group,catalog),'课程机构端')
 assert.equal(group.name,'cyan-org')
 assert.ok(applicationMatches(group,catalog,'课程'))
 assert.ok(applicationMatches(group,catalog,'CYAN-ORG'))
 assert.ok(applicationMatches(group,catalog,'dev'))
 assert.equal(applicationDisplayName(group,{}),'cyan-org')
})
test('names remain scoped to an environment and mixed aliases remain searchable',()=>{
 const both={name:'cyan-org',instances:[instance('dev'),instance('test-b')]}
 assert.equal(applicationDisplayName(both,catalog),'cyan-org')
 assert.ok(applicationMatches(both,catalog,'课程机构端'))
 const same={...catalog,'test-b/deployment/cyan-org':{displayName:'课程机构端'}}
 assert.equal(applicationDisplayName(both,same),'课程机构端')
})
test('deletion only finishes after a terminal server result',()=>{
 for(const state of ['planned','executing','verifying'])assert.equal(applicationJobFinished(state),false)
 for(const state of ['succeeded','partial','cancelled','failed_preflight','failed_execute','failed_verify'])assert.equal(applicationJobFinished(state),true)
})
