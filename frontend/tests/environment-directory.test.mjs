import {test} from 'node:test'
import assert from 'node:assert/strict'
import {registeredEnvironments,namespaceMatches,namespaceEnvironmentName} from '../src/utils/environmentDirectory.ts'
test('namespace browsing scopes never appear as registered environments',()=>{
 const rows=[{id:'dev',name:'开发环境',kind:'business'},{id:'system',name:'系统域',kind:'system'},{id:'namespace:default',name:'默认命名空间',kind:'unassigned'},{id:'namespace:tools',name:'工具命名空间',kind:'unassigned'}]
 assert.deepEqual(registeredEnvironments(rows).map(e=>e.id),['dev','system'])
 assert.equal(namespaceEnvironmentName({environmentId:'namespace:default'},rows),'未归属环境')
 assert.equal(namespaceEnvironmentName({environmentId:'dev',environmentName:'旧开发名称'},[{...rows[0],name:'研发环境'}]),'研发环境')
})
test('namespace lookup includes real identifiers, display names, owners and descriptions',()=>{
 const ns={name:'default',displayName:'OCR 工具',owner:'Platform',description:'共享工具服务'}
 for(const q of ['default','ocr','platform','工具服务','  OCR  '])assert.equal(namespaceMatches(ns,q),true)
 assert.equal(namespaceMatches(ns,'test-b'),false)
 assert.equal(namespaceMatches({name:'default'},''),true)
})
