import type {GatewayRoute,GatewaySpec} from '../api/gateway'

// Reopen from the current list, including a newer resource version supplied by
// polling. Never edit a retained details object or a replacement resource's UID.
export function gatewayEditDraft(routes:GatewayRoute[],requested:GatewayRoute):{route:GatewayRoute;spec:GatewaySpec}{
 const current=routes.find(r=>r.name===requested.name&&r.spec.uid===requested.spec.uid)
 if(!current)throw new Error('路由已变化或不在当前范围内，请刷新后重新打开。')
 if(!current.editable)throw new Error(current.readOnlyReason||'当前规则暂不支持编辑。')
 const spec=JSON.parse(JSON.stringify(current.spec)) as GatewaySpec
 spec.reason=''
 return {route:current,spec}
}
