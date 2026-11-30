import {test} from 'node:test'
import assert from 'node:assert/strict'
import {auditOutcome,auditTimeWindow,auditTime,auditLabel} from '../src/utils/audit.ts'
import {visibleNavigation,navigationActive} from '../src/utils/workspaceUX.ts'
test('audit distinguishes accepted asynchronous operations from execution success and rejection',()=>{
 for(const result of ['submitted','accepted','requested','intent'])assert.equal(auditOutcome({result}).value,'submitted')
 for(const result of ['ok','saved','succeeded','200','204'])assert.equal(auditOutcome({result}).value,'success')
 for(const result of ['denied','401','403'])assert.equal(auditOutcome({result}).value,'denied')
 for(const result of ['failed','409','500','unknown'])assert.equal(auditOutcome({result}).value,'failed')
 assert.equal(auditLabel({action:'application.business'}),'调整业务归属');assert.equal(auditLabel({action:'new.action',label:'明确操作'}),'明确操作')
})
test('audit custom windows validate order, include a timezone and display exact seconds',()=>{
 assert.equal(auditTime('2026-11-12T03:04:05Z'),'2026-11-12 11:04:05')
 assert.deepEqual(auditTimeWindow('7d','','',new Date('2026-11-12T00:00:00Z')),{start:'2026-11-05T00:00:00.000Z',end:''})
 assert.deepEqual(auditTimeWindow('custom','2026-11-12T11:04:05','2026-11-12T12:05:06'),{start:'2026-11-12T03:04:05.000Z',end:'2026-11-12T04:05:06.000Z'})
 for(const [start,end] of [['',''],['bad','2026-11-12T12:00'],['2026-11-12T13:00','2026-11-12T12:00']])assert.ok(auditTimeWindow('custom',start,end).error)
})
test('audit navigation requires both the task page and audit permission and has a distinct active state',()=>{
 for(const permissions of [[],['page.operations'],['audit.read']])assert.equal(visibleNavigation(permissions).flatMap(g=>g.items).some(i=>i.path==='/operations?tab=audit'),false)
 assert.equal(visibleNavigation(['page.operations','audit.read']).flatMap(g=>g.items).some(i=>i.path==='/operations?tab=audit'),true)
 assert.equal(navigationActive('/operations?tab=audit','/operations','audit'),true)
 assert.equal(navigationActive('/operations','/operations','audit'),false)
 assert.equal(navigationActive('/operations?tab=audit','/operations','jobs'),false)
})
