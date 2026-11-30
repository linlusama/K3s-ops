import { test } from 'node:test'
import assert from 'node:assert/strict'
import { serviceState, mergeObservationAlarms, traceWaterfall, metricText,traceLogTarget } from '../src/utils/observability.ts'
const service={ready:1,desired:1,reporting:true,instrumented:true,cpm:null,successRate:null}
test('trace to log navigation preserves the complete opaque ID, service and historical interval',()=>{
 const now=Date.parse('2026-10-30T08:00:00Z'),start=Date.parse('2026-10-26T09:00:00Z')
 const svc={namespace:'dev',kind:'deployment',name:'gold-api',business:'gold',pods:[{name:'gold-api-live'}]}
 const id='1912345678901234567.literal[trace].42'
 const target=traceLogTarget(id,svc,{startTime:start,endTime:start+5200,serviceInstanceName:'gold-api-live'},now)
 assert.equal(target.traceId,id);assert.equal(target.pod,'gold-api-live');assert.equal(target.namespace,'dev');assert.equal(target.business,'gold')
 assert.equal(target.start,'2026-10-26T08:58:00.000Z');assert.equal(target.end,'2026-10-26T09:02:05.200Z')
 assert.equal(traceLogTarget(id,svc,{startTime:start,endTime:start+5200,serviceInstanceName:'10.0.0.1@pid'},now).pod,undefined)
 const current=traceLogTarget(id,svc,{startTime:now-500,endTime:now+500},now)
 assert.equal(Date.parse(current.end),now)
 assert.equal(traceLogTarget(id,svc,{startTime:NaN,endTime:NaN},now).start,undefined)
 const old=traceLogTarget(id,svc,{startTime:start,endTime:start+5200,serviceInstanceName:'gold-api-deleted'},now)
 assert.equal(old.pod,'gold-api-deleted','An old trace must keep its actual Pod instead of searching a replacement')
 assert.equal(old.fromTrace,true)
})
test('missing telemetry and collector outages never become healthy zeroes',()=>{
 assert.equal(serviceState(service).label,'暂无请求样本')
 assert.equal(serviceState({...service,cpm:0,successRate:100}).severity,'ok')
 assert.equal(serviceState({...service,cpm:12},false).severity,'unknown')
 assert.equal(serviceState({...service,ready:0}).severity,'danger')
 assert.equal(serviceState({...service,reporting:false}).label,'等待上报')
 assert.equal(serviceState({...service,reporting:false,instrumented:false}).label,'未接入链路')
 assert.equal(metricText(null),'—');assert.equal(metricText(0,' ms'),'0 ms')
})
test('alarm merge preserves source identity, priority and recovery state',()=>{
 const alarm=(id,source,resolvedAt,severity='warning')=>({id,source,resolvedAt,severity,since:'2026-10-23T00:00:00Z'})
 const out=mergeObservationAlarms([alarm('same','Kubernetes'),alarm('critical','Kubernetes',undefined,'danger')],[alarm('same','SkyWalking'),alarm('resolved','SkyWalking','2026-10-23T01:00:00Z')])
 assert.equal(out.length,4);assert.equal(out[0].id,'critical');assert.equal(out.at(-1).id,'resolved')
})
test('waterfall resolves cross-process parents using segment IDs and keeps valid timing',()=>{
 const span=(segmentId,spanId,parentSpanId,startTime,endTime,refs=[])=>({segmentId,spanId,parentSpanId,startTime,endTime,refs})
 const spans=[span('child',0,-1,1010,1070,[{parentSegmentId:'root',parentSpanId:1}]),span('root',1,0,1005,1090),span('root',0,-1,1000,1100)]
 const result=traceWaterfall(spans)
 assert.equal(result.duration,100);assert.deepEqual(result.rows.map(r=>[r.span.segmentId,r.span.spanId,r.depth]),[['root',0,0],['root',1,1],['child',0,2]])
 assert.equal(result.rows[2].offset,10);assert.equal(result.rows[2].width,60)
})
test('waterfall tolerates missing parents, cycles, invalid clocks and zero duration',()=>{
 const base={segmentId:'x',spanId:0,parentSpanId:1,startTime:1000,endTime:1000,refs:[]}
 const cycle={...base,spanId:1,parentSpanId:0,endTime:1010}
 const data=traceWaterfall([base,cycle,{...base,spanId:2,startTime:NaN},{...base,spanId:3,endTime:900}])
 assert.equal(data.rows.length,2);assert.equal(new Set(data.rows.map(r=>r.span.spanId)).size,2)
 assert.ok(data.rows.every(r=>Number.isFinite(r.width)));assert.equal(traceWaterfall([]).rows.length,0)
})
