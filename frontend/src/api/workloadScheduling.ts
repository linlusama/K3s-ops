import { get, post } from './http'
import type { EnvironmentChangeProgress, EnvironmentPlan, EnvironmentTarget } from './workloadEnvironment'

export interface SchedulingNode {
  name: string
  standby: boolean
  needsAccess?: boolean
  reason?: string
  preferenceReason?: string
}

export interface WorkloadScheduling {
  revision: string
  targetNode: string
  fallback: boolean
  fallbackReason?: string
  replicas: number
  editable: boolean
  reason?: string
  autoReason?: string
  nodes: SchedulingNode[]
  managed: boolean
  job?: string
  activeChange?: EnvironmentChangeProgress
}

export interface SchedulingInput {
  targetNode: string
  fallback?: boolean
  revision: string
  requestId: string
  reason: string
  fingerprint?: string
}

export type SchedulingPlan = Omit<EnvironmentPlan, 'action'> & { action: 'scheduling' }

function root(target: EnvironmentTarget) {
  const path = [target.kind, target.name].map(encodeURIComponent).join('/')
  return '/api/v1/namespaces/' + encodeURIComponent(target.namespace) + '/workloads/' + path
}

function change(target: EnvironmentTarget, id: string) {
  return root(target) + '/scheduling-changes/' + encodeURIComponent(id)
}

export const workloadSchedulingApi = {
  read: (target: EnvironmentTarget) => get<WorkloadScheduling>(root(target) + '/scheduling'),
  plan: (target: EnvironmentTarget, body: SchedulingInput) => post<SchedulingPlan>(root(target) + '/scheduling-plans', body),
  submit: (target: EnvironmentTarget, body: SchedulingInput) => post<{jobId: string}>(root(target) + '/scheduling-changes', body),
  progress: (target: EnvironmentTarget, id: string) => get<EnvironmentChangeProgress>(change(target, id)),
  stopWaiting: (target: EnvironmentTarget, id: string) => post<EnvironmentChangeProgress>(change(target, id) + '/stop-waiting', {}),
}
