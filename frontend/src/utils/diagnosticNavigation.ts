import type {ObservedService,ObservationScope} from '../api/observability'

export function serviceLocation(service:Pick<ObservedService,'key'|'name'|'namespace'|'business'>,scope:ObservationScope,traceId=''){
 const query:Record<string,string>={tab:'applications',ns:service.namespace,name:service.name,serviceKey:service.key,range:scope.range,environment:scope.environment||'',business:service.business||scope.business||''}
 if(traceId)query.traceId=traceId
 return {path:'/observability',query}
}
