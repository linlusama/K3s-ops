import {test} from 'node:test'
import assert from 'node:assert/strict'
import {fetchTaskDetails} from '../src/utils/taskDetails.ts'

test('application task with rel prefix opens the job store without probing Jenkins releases',async()=>{
 const calls=[];const job={id:'rel-application-created',type:'application-create'}
 const result=await fetchTaskDetails(job.id,{job:async id=>{calls.push(['job',id]);return job},release:async()=>{throw Error('wrong task store')}})
 assert.deepEqual(result,{kind:'job',task:job});assert.deepEqual(calls,[['job',job.id]])
})
test('explicit release and legacy bookmarks use the correct task store',async()=>{
 const calls=[];const release={id:'release-history'}
 const api={job:async()=>{calls.push('job');throw Object.assign(Error('missing'),{code:404})},release:async()=>{calls.push('release');return release}}
 assert.equal((await fetchTaskDetails(release.id,api,'release')).kind,'release');assert.deepEqual(calls,['release'])
 calls.length=0;assert.equal((await fetchTaskDetails(release.id,api)).kind,'release');assert.deepEqual(calls,['job','release'])
})
test('permission and network failures never probe another task store',async()=>{
 for(const code of [0,403,503]){let releaseCalls=0;const error=Object.assign(Error('unavailable'),{code});await assert.rejects(fetchTaskDetails('rel-task',{job:async()=>{throw error},release:async()=>{releaseCalls++;return {}}}),e=>e===error);assert.equal(releaseCalls,0)}
})
