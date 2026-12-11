// Types and calls for byonas-web's /api. The shapes mirror the Go structs in
// internal/overview, internal/system, internal/zfs, internal/mdraid
// and internal/mounts.

export interface SystemInfo {
  hostname: string
  kernel: string
  debian: string
  uptime_seconds: number
}

export interface Pool {
  name: string
  size: number
  alloc: number
  free: number
  health: string
  used_percent: number
}

export interface RaidArray {
  name: string
  level: string
  active: boolean
  disks: number
  working: number
  failed: number
  sync?: string
  progress?: number
  state: 'ok' | 'degraded' | 'inactive'
}

export interface Filesystem {
  mount: string
  device: string
  type: string
  size: number
  used: number
  free: number
  used_percent: number
}

export interface Overview {
  safe: boolean
  attention: string[]
  notes: string[]
  system: SystemInfo
  pools: Pool[]
  arrays: RaidArray[]
  filesystems: Filesystem[]
}

export class ApiError extends Error {}

// Unauthorized means the session is gone: the app shows the login form.
export class Unauthorized extends ApiError {}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const res = await fetch(path, {
    method,
    signal,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
  })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (res.status === 401 && path !== '/api/login') throw new Unauthorized(data?.error ?? 'Not logged in.')
  if (!res.ok) throw new ApiError(data?.error ?? `byonas-web answered ${res.status}.`)
  return data as T
}

export interface Session {
  user: string
}

export const getSession = () => request<Session>('GET', '/api/session')
export const login = (user: string, password: string) => request<Session>('POST', '/api/login', { user, password })
export const logout = () => request<void>('POST', '/api/logout')
export const getOverview = (signal?: AbortSignal) => request<Overview>('GET', '/api/overview', undefined, signal)
