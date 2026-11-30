import {test} from 'node:test'
import assert from 'node:assert/strict'
import {defaultMCPActions,toggleMCPAction} from '../src/utils/mcpActions.ts'

test('MCP defaults stay read-only when new write actions are introduced',()=>{
 const actions=defaultMCPActions(['applications.read','logs.read','config.read','applications.configure','pods.restart','jenkins.read','jenkins.trigger','future.write'])
 assert.deepEqual(actions,['applications.read','logs.read','config.read','jenkins.read'])
})
test('environment write selection includes prerequisites and removes writes when a prerequisite is removed',()=>{
 const write=toggleMCPAction(['applications.read'],'applications.configure',true)
 for(const action of ['applications.configure','config.read','pods.restart'])assert.ok(write.includes(action))
 for(const action of ['config.read','pods.restart']){
  const next=toggleMCPAction(write,action,false)
  assert.ok(!next.includes('applications.configure'))
  assert.ok(next.includes('applications.read'))
 }
 assert.ok(toggleMCPAction([],'jenkins.trigger',true).includes('jenkins.read'))
 assert.ok(!toggleMCPAction(['jenkins.read','jenkins.trigger'],'jenkins.read',false).includes('jenkins.trigger'))
})
