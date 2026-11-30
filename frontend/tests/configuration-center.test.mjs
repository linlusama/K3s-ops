import {test} from 'node:test'
import assert from 'node:assert/strict'
import {allowedConfigurationSections,configurationSection,canAccessPage,legacyNacosLocation} from '../src/utils/configurationCenter.ts'

test('one configuration entry preserves independently granted section permissions',()=>{
 assert.deepEqual(allowedConfigurationSections(['page.nacos']).map(s=>s.id),['nacos'])
 assert.deepEqual(allowedConfigurationSections(['page.config']).map(s=>s.id),['configmap','secret'])
 assert.equal(canAccessPage('/config',['page.nacos']),true)
 assert.equal(canAccessPage('/config',['page.config']),true)
 assert.equal(canAccessPage('/config',['nacos.read']),false)
 assert.equal(canAccessPage('/applications',['page.config']),false)
 assert.equal(configurationSection('nacos',['page.config']),'configmap')
 assert.equal(configurationSection('secret',['page.nacos']),'nacos')
 assert.equal(configurationSection('unknown',['page.config','page.nacos']),'nacos')
 assert.equal(configurationSection('nacos',[]),undefined)
})
test('legacy Nacos links retain exact tenant, business group and create intent',()=>{
 const query={instance:'nacos-dev',tenant:'',group:'SAMPLE_SHOP_GROUP',create:'1',tab:'secret'}
 assert.deepEqual(legacyNacosLocation(query),{path:'/config',query:{...query,tab:'nacos'}})
 assert.equal(query.tab,'secret')
})
