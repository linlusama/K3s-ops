import {test} from 'node:test'
import assert from 'node:assert/strict'
import {instanceLogLocation,instanceLogTargetFromQuery,instanceLogForRecord} from '../src/utils/instanceLogs.ts'

const record={namespace:'test-b',pod:'api-74c5d69c4f-q2z8x',container:'business'}
const start='2026-10-26T08:58:00.000Z',end='2026-10-26T09:02:00.000Z'

test('instance log deep links restore the precise Pod, container and previous execution without running a log search',()=>{
 const link=instanceLogLocation({...record,range:'custom',start,end,previous:true,environment:'test-b',business:'gold'})
 assert.equal(link.path,'/observability');assert.equal(link.query.logView,'instance')
 assert.equal(link.query.environment,'test-b');assert.equal(link.query.business,'gold')
 assert.deepEqual(instanceLogTargetFromQuery(link.query),{target:{...record,range:'custom',start,end,previous:true},error:''})
 for(const key of ['traceId','keyword','source','run'])assert.equal(key in link.query,false,key+' must not turn raw Pod logs into another filtered search')
})

test('raw log links use the selected record and successful search snapshot even after the form changes',()=>{
 const options={range:'1h',previous:true}
 const target=instanceLogForRecord(record,options,{timeWindow:{range:'1h',start},queriedAt:end})
 assert.deepEqual(target,{...record,previous:true,range:'custom',start,end})
 assert.deepEqual(options,{range:'1h',previous:true})
 assert.equal(instanceLogTargetFromQuery(instanceLogLocation(target).query).target.container,'business')
})

test('all retained logs and ordinary Pod links keep their original range without fabricated time bounds',()=>{
 const all=instanceLogForRecord(record,{range:'all',previous:false},{timeWindow:{range:'all'},queriedAt:end})
 assert.deepEqual(all,{...record,range:'all',previous:false})
 assert.equal(instanceLogTargetFromQuery(instanceLogLocation(all).query).target.range,'all')
 const ordinary=instanceLogTargetFromQuery(instanceLogLocation({namespace:'dev',pod:record.pod}).query)
 assert.equal(ordinary.target.range,'1h');assert.equal(ordinary.target.container,'');assert.equal(ordinary.target.previous,false)
})

test('seven-day scans finishing later still produce a valid interval containing the chosen record',()=>{
 const a='2026-10-19T09:00:00.000Z',b='2026-10-26T09:00:30.000Z'
 for(const timestamp of ['2026-10-19T09:00:01.000Z','2026-10-26T09:00:29.000Z']){
  const target=instanceLogForRecord({...record,timestamp},{range:'7d',previous:false},{timeWindow:{range:'7d',start:a},queriedAt:b})
  assert.equal(Date.parse(target.end)-Date.parse(target.start),7*86400000)
  assert.ok(Date.parse(target.start)<=Date.parse(timestamp)&&Date.parse(timestamp)<Date.parse(target.end))
  assert.equal(instanceLogTargetFromQuery(instanceLogLocation(target).query).error,'')
 }
})

test('malformed instance targets fail explicitly instead of querying a default container or another application',()=>{
 const query=instanceLogLocation({...record,range:'custom',start,end}).query
 for(const changes of [{ns:''},{ns:'../dev'},{pod:''},{pod:['other']},{pod:'api..other'},{container:['sidecar']},{container:'bad/container'},{logRange:'unknown'},{logRange:['1h']},{previous:true},{previous:['true']},{previous:'maybe'},{logStart:'bad'},{logEnd:undefined},{logEnd:start},{logStart:'2026-10-01T00:00:00Z'},{logRange:'1h'}]){
  const parsed=instanceLogTargetFromQuery({...query,...changes})
  assert.ok(parsed.error,JSON.stringify(changes));assert.equal(parsed.target,undefined)
 }
})
