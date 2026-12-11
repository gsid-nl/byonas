// Types and calls for byonas-web's /api. The shapes mirror the Go structs in
// internal/overview, internal/system and internal/zfs.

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

export interface Overview {
  safe: boolean
  attention: string[]
  system: SystemInfo
  pools: Pool[]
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
