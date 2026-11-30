import { api, del, post } from './http'
import type { EnvironmentTarget } from './workloadEnvironment'

export type NodePortProtocol = 'TCP' | 'UDP' | 'HTTP' | 'HTTPS'

export interface NodePortMapping {
  service: string
  serviceUID: string
  targetPort: number
  nodePort: number
  protocol: NodePortProtocol
  address: string
}

export interface NodePortSuggestion {
  container: string
  name?: string
  port: number
  transport: 'TCP' | 'UDP'
}

export interface WorkloadNodePorts {
  workloadUID: string
  items: NodePortMapping[]
  ports: NodePortSuggestion[]
  editable: boolean
  reason?: string
  createReason?: string
}

function path(target: EnvironmentTarget) {
  const [namespace, kind, name] = [target.namespace, target.kind, target.name].map(encodeURIComponent)
  return `/api/v1/namespaces/${namespace}/workloads/${kind}/${name}/nodeport-mappings`
}

export const workloadNodePortsApi = {
  read: (target: EnvironmentTarget, signal?: AbortSignal) =>
    api<WorkloadNodePorts>(path(target), { signal }).then(r => r.data),
  create: (target: EnvironmentTarget, body: { workloadUID: string; targetPort: number; protocol: NodePortProtocol }) =>
    post<NodePortMapping>(path(target), body),
  remove: (target: EnvironmentTarget, mapping: NodePortMapping) =>
    del<{ removed: boolean }>(`${path(target)}/${encodeURIComponent(mapping.service)}?uid=${encodeURIComponent(mapping.serviceUID)}`),
}
