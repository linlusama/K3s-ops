import {test} from 'node:test'
import assert from 'node:assert/strict'
import {serviceLocation} from '../src/utils/diagnosticNavigation.ts'

test('service and trace deep links identify the exact workload and preserve opaque trace IDs',()=>{
 const service={key:'dev/deployment/shopapp-course-api',name:'shopapp-course-api',namespace:'dev',business:'gold'}
 const scope={range:'7d',environment:'dev',business:'cyan'}
 const id='1912345678901234567.opaque[trace]+/='
 const target=serviceLocation(service,scope,id)
 assert.equal(target.path,'/observability')
 assert.deepEqual(target.query,{tab:'applications',ns:'dev',name:service.name,serviceKey:service.key,range:'7d',environment:'dev',business:'gold',traceId:id})
 const encoded=new URLSearchParams(target.query)
 assert.equal(new URLSearchParams(encoded.toString()).get('traceId'),id)
 assert.equal(scope.business,'cyan','Opening a diagnostic tab must not change the source page scope')
 const other=serviceLocation({...service,key:'test-b/deployment/'+service.name,namespace:'test-b'},{range:'1h',environment:'test-b'})
 assert.notEqual(other.query.serviceKey,target.query.serviceKey)
 assert.equal(other.query.environment,'test-b')
 assert.equal('traceId' in other.query,false)
})
