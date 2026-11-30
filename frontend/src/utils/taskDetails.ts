import type {Job} from '../api/types'
import type {ReleaseRecord} from '../api/releases'

export type TaskKind='job'|'release'
type TaskResult={kind:'job';task:Job}|{kind:'release';task:ReleaseRecord}
export async function fetchTaskDetails(id:string,api:{job:(id:string)=>Promise<Job>;release:(id:string)=>Promise<ReleaseRecord>},kind?:TaskKind):Promise<TaskResult>{
  if(kind==='release')return {kind:'release',task:await api.release(id)}
  try{return {kind:'job',task:await api.job(id)}}
  catch(error){if(kind==='job'||!error||typeof error!=='object'||!('code' in error)||error.code!==404)throw error}
  return {kind:'release',task:await api.release(id)}
}

export function jobStateSeverity(s: string): string {
  if (s === 'succeeded') return 'ok'
  if (s.startsWith('failed') || s === 'partial') return 'danger'
  if (s === 'cancelled') return 'unknown'
  return 'warning'
}
export const jobStateLabels: Record<string, string> = {
  cancelling: '正在取消', created: '已创建', preflight: '预检中', executing: '执行中', verifying: '验证中', ready: '待执行',
  succeeded: '成功', failed_preflight: '预检失败', failed_execute: '执行失败',
  failed_verify: '验证失败', partial: '部分成功/需处理', cancelled: '已取消', pending_approval: '待审批',
}
export const jobTypeLabels: Record<string, string> = { 'workload-power':'停止 / 恢复运行', 'application-delete':'应用删除','application-migrate':'资源名称迁移', scale: '扩缩容', 'configmap-change': '配置变更', 'environment-create': '环境创建', 'application-create':'应用创建', 'application-config':'应用配置','application-publish-config':'发布配置','application-scheduling':'应用调度','application-resources':'应用资源配置','application-environment':'环境变量与重启', 'ingress-change':'网关路由' }
