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

export async function getOverview(signal?: AbortSignal): Promise<Overview> {
  const res = await fetch('/api/overview', { signal, headers: { Accept: 'application/json' } })
  const body = await res.json().catch(() => null)
  if (!res.ok) {
    throw new ApiError(body?.error ?? `byonas-web answered ${res.status}.`)
  }
  return body as Overview
}
