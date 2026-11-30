import {test} from 'node:test'
import assert from 'node:assert/strict'
import {highlightLog} from '../src/utils/logQuery.ts'
test('log highlights treat regex and markup as literal text and preserve source text',()=>{
 for(const [text,query] of [['order [1].* failed [1].*','[1].*'],['<script>alert(1)</script>','<script>'],['ERROR 错误 error','ERROR']]){
  const parts=highlightLog(text,query)
  assert.equal(parts.map(p=>p.text).join(''),text)
  assert.ok(parts.some(p=>p.match))
  assert.ok(parts.filter(p=>p.match).every(p=>p.text.toLowerCase()===query.toLowerCase()))
 }
 assert.deepEqual(highlightLog('abc',''),[{text:'abc',match:false}])
 assert.deepEqual(highlightLog('abc','missing'),[{text:'abc',match:false}])
})
