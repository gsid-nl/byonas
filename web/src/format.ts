// Sizes in binary units, as zpool and df show them.
const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']

export function bytes(n: number): string {
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(i === 0 || n >= 100 ? 0 : 1)} ${units[i]}`
}

// rate is a speed: "12.3 MiB/s".
export const rate = (n: number): string => `${bytes(n)}/s`

export function uptime(seconds: number): string {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  if (days > 0) return `${days}d ${hours}h`
  const minutes = Math.floor((seconds % 3600) / 60)
  return `${hours}h ${minutes}m`
}

// duration is how long something has lasted: "3d 2h", "12h 40m", "5m".
export function duration(seconds: number): string {
  if (seconds < 60) return 'less than a minute'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days}d ${hours}h`
  if (hours > 0) return `${hours}h ${minutes}m`
  return `${minutes}m`
}

// moment is a unix time as a date and time: "11 Dec 2026, 19:49".
export function moment(unix: number): string {
  return new Date(unix * 1000).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
}

export function clock(d: Date): string {
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

// ago turns a unix time into "3 days ago", "2 hours ago" or "just now".
export function ago(unix: number, now = Date.now()): string {
  const s = Math.max(0, Math.round(now / 1000 - unix))
  if (s < 60) return 'just now'
  const units: [number, string][] = [
    [86400, 'day'],
    [3600, 'hour'],
    [60, 'minute'],
  ]
  for (const [size, name] of units) {
    const n = Math.floor(s / size)
    if (n >= 1) return `${n} ${name}${n === 1 ? '' : 's'} ago`
  }
  return 'just now'
}

// Kinds of automatic snapshot, as byonasd names them.
export const SNAPSHOT_KINDS = ['hourly', 'daily', 'weekly', 'monthly'] as const
export type SnapshotKind = (typeof SNAPSHOT_KINDS)[number]

// parseSchedule reads "hourly=24,daily=14" into how many of each kind to keep.
export function parseSchedule(value: string): Partial<Record<SnapshotKind, number>> {
  const out: Partial<Record<SnapshotKind, number>> = {}
  for (const part of value.split(',')) {
    const [kind, n] = part.trim().split('=')
    if ((SNAPSHOT_KINDS as readonly string[]).includes(kind) && Number(n) > 0) out[kind as SnapshotKind] = Number(n)
  }
  return out
}

// schedule turns a schedule into words: "24 hourly, 14 daily", or "off".
export function schedule(value: string): string {
  const s = parseSchedule(value)
  const parts = SNAPSHOT_KINDS.filter((k) => s[k]).map((k) => `${s[k]} ${k}`)
  return parts.length ? parts.join(', ') : 'off'
}

// hours turns a disk's power-on hours into "5 hours", "40 days" or "3.2 years".
export function hours(h: number): string {
  if (h < 48) return `${h} hour${h === 1 ? '' : 's'}`
  if (h < 24 * 120) return `${Math.round(h / 24)} days`
  return `${(h / 8760).toFixed(1)} years`
}

// diskKind says what a disk is: "SATA hard disk", "NVMe SSD".
export function diskKind(d: { transport?: string; rotational: boolean }): string {
  const t = d.transport
  const what = d.rotational ? 'hard disk' : 'SSD'
  if (t === 'nvme') return 'NVMe SSD'
  if (t === 'sata' || t === 'sas' || t === 'usb') return `${t.toUpperCase()} ${what}`
  if (t === 'virtio') return 'virtual disk'
  return what
}
