import {test} from 'node:test'
import assert from 'node:assert/strict'
import {logTimeSelection,splitContainerLog,localDateTimeInput} from '../src/utils/logTimeRange.ts'
test('custom log time range converts selected local instants to UTC',()=>{
 const now=Date.parse('2026-10-27T08:00:00Z')
 const r=logTimeSelection('custom','2026-10-27T15:00:00+08:00','2026-10-27T15:30:00+08:00',now)
 assert.equal(r.error,'');assert.equal(r.value.start,'2026-10-27T07:00:00.000Z');assert.equal(r.value.end,'2026-10-27T07:30:00.000Z')
 assert.deepEqual(logTimeSelection('15m','','',now).value,{range:'15m'})
})
test('log time range rejects reversed, future, missing and unbounded custom intervals',()=>{
 const now=Date.parse('2026-10-27T08:00:00Z')
 for(const [a,b] of [['',''],['2026-10-27T07:30:00Z','2026-10-27T07:00:00Z'],['2026-10-27T07:00:00Z','2026-10-28T00:00:00Z'],['2026-10-01T00:00:00Z','2026-10-27T00:00:00Z']])assert.ok(logTimeSelection('custom',a,b,now).error)
})
test('container timestamps are separated without modifying application output',()=>{
 const line='2026-10-26T07:00:00.123456789Z  ERROR traceId=abc failed'
 assert.equal(splitContainerLog(line).body,' ERROR traceId=abc failed');assert.match(splitContainerLog(line).time,/\d{2}-\d{2} \d{2}:\d{2}:\d{2}/)
 assert.deepEqual(splitContainerLog('  at example.Task.run(Task.java:1)'),{time:'',body:'  at example.Task.run(Task.java:1)'})
 assert.match(localDateTimeInput(new Date('2026-10-27T07:00:00Z')),/^2026-10-27T\d{2}:00:00$/)
})
