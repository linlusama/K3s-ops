export interface ResourceIdentity {
  code: string
  title: string
  purpose: string
}

export function resourceIdentity(name: string): ResourceIdentity {
  return { code: name, title: name, purpose: '业务用途待确认' }
}
