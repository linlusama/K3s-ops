// 原生 fetch 封装：Bearer/cookie 双通道、401 统一跳登录、错误归一。
// 零 HTTP 库依赖（阶段1约定）。
import type { ApiError, Envelope } from './types'

const TOKEN_KEY = 'k3sops_token'

export function getToken(): string {
  return localStorage.getItem(TOKEN_KEY) ?? ''
}
export function setToken(t: string) {
  localStorage.setItem(TOKEN_KEY, t)
}
export function clearToken() {
  localStorage.removeItem(TOKEN_KEY)
}

export class HttpError extends Error {
  code: number
  readonly missingEnvironment: string[]
  constructor(code: number, message: string, missingEnvironment: string[] = []) {
    super(message)
    this.code = code
    this.missingEnvironment = missingEnvironment
  }
}

/** 记录上次成功信封的 meta（供全局 stale 指示） */
export let lastMeta: Envelope<unknown>['meta'] | null = null

export async function api<T>(path: string, init?: RequestInit): Promise<Envelope<T>> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  if (init?.body) headers['Content-Type'] = 'application/json'

  let resp: Response
  try {
    resp = await fetch(path, { ...init, headers })
  } catch (e) {
    throw new HttpError(0, '网络错误：无法连接平台后端')
  }

  const body = (await resp.json().catch(() => null)) as (Envelope<T> & Partial<ApiError>) | null

  if (resp.status === 401) {
    // 保留服务端具体原因（如"用户名或密码错误"/"失败次数过多"），仅登录态过期时跳转
    const msg = body?.error?.message ?? '未登录或会话过期'
    // An old in-flight request cannot revoke a newer login. A rejected login
    // is a credentials error, not evidence that an existing session expired.
    if (path.split('?')[0] !== '/api/v1/auth/login' && getToken() === token) {
      clearToken()
      if (!location.pathname.startsWith('/login')) {
        location.href = '/login?redirect=' + encodeURIComponent(location.pathname + location.search)
      }
    }
    throw new HttpError(401, msg)
  }

  if (!resp.ok || !body) {
    const msg = body?.error?.message ?? `HTTP ${resp.status}`
    throw new HttpError(resp.status, msg, body?.error?.missingEnvironment)
  }
  lastMeta = body.meta
  return body
}

export function get<T>(path: string): Promise<T> {
  return api<T>(path).then((e) => e.data)
}

export function post<T>(path: string, body: unknown): Promise<T> {
  return api<T>(path, { method: 'POST', body: JSON.stringify(body) }).then((e) => e.data)
}

export function del<T>(path: string): Promise<T> {
  return api<T>(path, { method: 'DELETE' }).then((e) => e.data)
}

export function put<T>(path: string, body: unknown): Promise<T> {
  return api<T>(path, { method: 'PUT', body: JSON.stringify(body) }).then((e) => e.data)
}
