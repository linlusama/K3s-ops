import type {AuditEntry} from '../api/types'
export const auditCategories=[{value:'',label:'全部操作类型'},{value:'auth',label:'登录与退出'},{value:'application',label:'应用管理'},{value:'publish',label:'发布与回滚'},{value:'pod',label:'Pod 与副本'},{value:'config',label:'配置变更'},{value:'network',label:'网关与入口'},{value:'environment',label:'环境与名称空间'},{value:'access',label:'账号与权限'},{value:'node',label:'节点操作'},{value:'task',label:'任务控制'},{value:'catalog',label:'服务台账'},{value:'release-record',label:'发布单'},{value:'automation',label:'MCP 接入'},{value:'system',label:'系统操作'}]
const labels:Record<string,string>={'application.rename':'修改应用展示名称','application.business':'调整业务归属','application.create':'新建应用','application.delete':'删除应用','application.migrate':'迁移资源名称','application.configure':'修改应用配置','application.environment':'修改环境变量或重启','application.scheduling':'调整应用调度','application.scheduling.completed':'应用调度完成','application.scheduling.stop-waiting':'停止等待应用调度','application.resources':'修改资源额度','application.publish-config':'修改发布配置','application.environment.stop-waiting':'停止等待实例就绪','workload.stop':'停止应用全部 Pod','workload.resume':'恢复应用运行','pod.restart':'重启 Pod','pod.delete':'删除失败 Pod','scale.execute':'调整副本数量','jenkins.deploy':'发布应用','jenkins.rollback':'回滚版本','jenkins.cancel':'取消发布','auth.login':'登录平台','auth.logout':'退出登录','catalog.write':'编辑服务台账','configmap.change':'修改集群配置','nacos.publish':'发布 Nacos 配置','job.cancel':'取消任务','job.retry':'重新执行任务','job.rollback':'回退任务变更','mcp.request':'MCP 操作请求'}
export function auditLabel(entry:AuditEntry){return entry.label||labels[entry.action]||entry.action}
export function auditOutcome(entry:AuditEntry):{value:string;label:string;severity:string}{
 const result=entry.result
 if(['ok','saved','succeeded','success','verified=true','allowed'].includes(result))return {value:'success',label:'成功',severity:'ok'}
 if(result==='cancelled')return {value:'success',label:'已取消',severity:'unknown'}
 if(['submitted','accepted','requested','intent','pending','queued'].includes(result))return {value:'submitted',label:'已提交',severity:'warning'}
 if(['denied','forbidden','401','403'].includes(result))return {value:'denied',label:'已拒绝',severity:'warning'}
 if(/^2\d\d$/.test(result))return {value:'success',label:'成功',severity:'ok'}
 return {value:'failed',label:'失败',severity:'danger'}
}
export function auditTimeWindow(range:string,start:string,end:string,now=new Date()):{start:string;end:string;error?:string}{
 if(range==='custom'){
  if(!start||!end)return {start:'',end:'',error:'请选择完整的开始与结束时间。'}
  const first=new Date(start+'+08:00'),last=new Date(end+'+08:00')
  if(!Number.isFinite(first.getTime())||!Number.isFinite(last.getTime()))return {start:'',end:'',error:'时间格式无效。'}
  if(first>last)return {start:'',end:'',error:'开始时间不能晚于结束时间。'}
  return {start:first.toISOString(),end:last.toISOString()}
 }
 const hours:Record<string,number>={'24h':24,'7d':168,'30d':720}
 return {start:hours[range]?new Date(now.getTime()-hours[range]!*3600000).toISOString():'',end:''}
}
export function auditTime(value:string){
 const date=new Date(value);if(!Number.isFinite(date.getTime()))return '—'
 return new Intl.DateTimeFormat('sv-SE',{timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}).format(date)
}
