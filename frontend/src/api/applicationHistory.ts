import type { ReleaseRecord } from './releases'
import type { Job } from './types'
import { api } from './http'

export interface HistoryTarget {
  namespace: string
  kind: string
  name: string
}

export interface HistoricalBuild {
  actor: string
  number: number
  building: boolean
  result: string | null
  timestamp: number
  url: string
  parameters: Record<string, string>
}

export interface ApplicationHistory {
  releases: ReleaseRecord[]
  builds: HistoricalBuild[]
  jobs: Pick<Job, 'id' | 'type' | 'actor' | 'state' | 'createdAt'>[]
  pipeline: { state: '' | 'unlinked' | 'restricted' | 'shared' | 'unavailable' | 'ready'; job?: string; url?: string }
  showReleases: boolean
  showJobs: boolean
  limited: boolean
}

function historyPath({ namespace, kind, name }: HistoryTarget) {
  return `/api/v1/namespaces/${encodeURIComponent(namespace)}/applications/${encodeURIComponent(kind)}/${encodeURIComponent(name)}/history`
}

export const applicationHistoryApi = {
  list: (target: HistoryTarget, signal: AbortSignal) =>
    api<ApplicationHistory>(historyPath(target), { signal }).then(response => response.data),
  buildConsole: (target: HistoryTarget, number: number) => `${historyPath(target)}/builds/${number}/console`,
}
