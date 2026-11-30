import {test} from 'node:test'
import assert from 'node:assert/strict'
import {userRoleIds,sameRoleSet,accountMatches,scopeAllows,scopeRestricted} from '../src/utils/accessRoles.ts'

test('frontend grants do not widen legacy backend permissions across namespaces',()=>{
 const dev={allBusinesses:true,businesses:[],allNamespaces:false,namespaces:['dev']}
 const front={allBusinesses:true,businesses:[],allNamespaces:false,namespaces:['dev','test-b'],applicationTypes:['frontend']}
 const combined={anyOf:[dev,front]}
 assert.equal(scopeAllows(combined,'test-b','gold','frontend'),true)
 assert.equal(scopeAllows(combined,'test-b','cyan','frontend'),true)
 assert.equal(scopeAllows(combined,'test-b','gold','backend'),false)
 assert.equal(scopeAllows(combined,'test-b','gold','unknown'),false)
 assert.equal(scopeAllows(combined,'dev','gold','backend'),true)
 assert.equal(scopeAllows(combined,'production','gold','frontend'),false)
 assert.equal(scopeAllows(front,'test-b','gold'),false)
 assert.equal(scopeRestricted({...front,allNamespaces:true}),true)
})

test('legacy accounts and selected role sets remain compatible without mutating input',()=>{
 const ids=['viewer','admin','cyan-dev','viewer'],before=[...ids]
 assert.deepEqual(userRoleIds({role:'viewer'}),['viewer'])
 assert.deepEqual(userRoleIds({role:'viewer',roles:[]}),[],'clearing the picker must not silently restore the legacy role')
 assert.deepEqual(userRoleIds({role:'viewer',roles:ids}),['admin','cyan-dev','viewer'])
 assert.deepEqual(ids,before)
 assert.equal(sameRoleSet(['viewer','cyan-dev'],['cyan-dev','viewer']),true)
 assert.equal(sameRoleSet(['viewer','cyan-dev'],['viewer']),false)
})
test('account search matches secondary role names and identifiers, with multiple keywords',()=>{
 const user={username:'member',displayName:'张三',role:'viewer',roles:['viewer','cyan-dev']}
 const roles=[{id:'viewer',name:'观察者'},{id:'cyan-dev',name:'课程开发发布'}]
 for(const q of ['课程','cyan-dev','张三 课程','ＭＥＭＢＥＲ 课程'])assert.equal(accountMatches(user,roles,q),true,q)
 assert.equal(accountMatches(user,roles,'商城'),false)
})
test('separate role scope pairs remain separate and capability intersections stay narrow',()=>{
 const cyan={allNamespaces:false,namespaces:['dev'],allBusinesses:false,businesses:['cyan']}
 const gold={allNamespaces:false,namespaces:['test-b'],allBusinesses:false,businesses:['gold']}
 const combined={allNamespaces:false,namespaces:['dev','test-b'],allBusinesses:false,businesses:['cyan','gold'],anyOf:[cyan,gold]}
 assert.equal(scopeAllows(combined,'dev','cyan'),true);assert.equal(scopeAllows(combined,'test-b','gold'),true)
 assert.equal(scopeAllows(combined,'dev','gold'),false);assert.equal(scopeAllows(combined,'test-b','cyan'),false)
 assert.equal(scopeAllows({allOf:[combined,cyan]},'test-b','gold'),false)
 assert.equal(scopeAllows({allOf:[combined,cyan]},'dev','cyan'),true)
 assert.equal(scopeAllows(null,'dev','gold'),true)
})
test('partial wildcards across roles do not look like a global grant in the UI',()=>{
 const devAll={allNamespaces:false,namespaces:['dev'],allBusinesses:true,businesses:[]}
 const cyanAll={allNamespaces:true,namespaces:[],allBusinesses:false,businesses:['cyan']}
 const combined={allNamespaces:true,namespaces:['dev'],allBusinesses:true,businesses:['cyan'],anyOf:[devAll,cyanAll]}
 assert.equal(scopeRestricted(combined),true)
 assert.equal(scopeAllows(combined,'test-b','gold'),false)
 assert.equal(scopeAllows(combined,'test-b','cyan'),true)
 assert.equal(scopeRestricted(null),false)
 assert.equal(scopeRestricted({allOf:[null,combined]}),true)
})
