import {test} from 'node:test'
import assert from 'node:assert/strict'
import {chartDomain,cleanPoints,nearestPoint,hourLabel} from '../src/utils/chartData.ts'

test('trend and capacity modes use the selected series without clipping or moving zero',()=>{
 const usage={points:[[100,2000],[200,3000]]},request={points:[[100,12000],[200,13000]]},capacity={points:[[100,108000],[200,108000]]}
 const trend=chartDomain([usage,request]),comparison=chartDomain([usage,request,capacity])
 assert.equal(trend.t0,100);assert.equal(trend.t1,200)
 assert.ok(trend.max>=13000&&trend.max<108000)
 assert.ok(comparison.max>=108000)
 assert.equal(chartDomain([]),null)
 assert.ok(chartDomain([{points:[[100,0]]}]).t1>100)
})
test('hover snaps to real samples, handles edges, and never interpolates values',()=>{
 const points=[[100,1],[120,9],[180,2]]
 assert.deepEqual(nearestPoint(points,119),[120,9])
 assert.deepEqual(nearestPoint(points,-1),[100,1])
 assert.deepEqual(nearestPoint(points,Infinity),[180,2])
 assert.equal(nearestPoint([],120),undefined)
 assert.deepEqual(cleanPoints([[120,9],[NaN,2],[100,1],[180,Infinity]]),[[100,1],[120,9]])
})
test('large history windows do not exceed argument limits',()=>{
 const points=Array.from({length:200000},(_,i)=>[i, i%200])
 const bounds=chartDomain([{points}]);assert.equal(bounds.t1,199999);assert.ok(bounds.max>=199)
})
test('event hours use the viewer timezone instead of raw UTC string slices',()=>{
 const iso='2026-10-09T08:00:00Z'
 assert.equal(hourLabel(iso),new Date(iso).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false}))
})
test('memory axis ticks are expressed in whole Gi rather than decimal byte boundaries',()=>{
 const gi=1024**3,b=chartDomain([{points:[[1,53*gi]]}],gi)
 assert.equal(b.max,60*gi);assert.equal(b.step,20*gi)
})
