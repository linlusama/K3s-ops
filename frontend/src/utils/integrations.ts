import type { JenkinsJob } from '../api/types'

// Never guess a publishing target from a partial or ambiguous application name.
export function catalogJob(jobs: JenkinsJob[], configured: string): JenkinsJob | undefined {
  if (!configured) return undefined
  const exact = jobs.find(j => j.name === configured)
  if (exact) return exact
  const matches = jobs.filter(j => j.name.endsWith('/' + configured))
  return matches.length === 1 ? matches[0] : undefined
}

export function applicationJobBindings(jobs:JenkinsJob[],catalog:Record<string,{jenkinsJob?:string}>,instances:{ns:string;wl:{kind:string;name:string}}[]){
 return instances.map(i=>{const configured=catalog[`${i.ns}/${i.wl.kind}/${i.wl.name}`]?.jenkinsJob||'';return {namespace:i.ns,kind:i.wl.kind,name:i.wl.name,configured,job:catalogJob(jobs,configured)}})
}

export function harborImage(image: string, baseURL: string) {
  let registry: string
  try { registry = new URL(baseURL).host.toLowerCase() } catch { return null }
  const slash = image.indexOf('/')
  if (slash < 1 || image.slice(0, slash).toLowerCase() !== registry) return null
  const path = image.slice(slash + 1)
  const [tagged = '', digest = ''] = path.split('@')
  const colon = tagged.lastIndexOf(':')
  const repo = colon > tagged.lastIndexOf('/') ? tagged.slice(0, colon) : tagged
  const tag = colon > tagged.lastIndexOf('/') ? tagged.slice(colon + 1) : digest ? '' : 'latest'
  if (!repo.includes('/') || repo.split('/').some(p => !p || p === '.' || p === '..')) return null
  return { repo, tag, digest, image }
}
