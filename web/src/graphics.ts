// Graphics chips and the services of a compose file that have one. An Intel
// or AMD chip is a device, the chip's render node, and the group that may
// use it; an NVIDIA card is a reservation NVIDIA's container toolkit fills.

import type { GpuChip } from './api'
import { deviceSource, isNvidiaReservation, type Service } from './compose'

const isNvidia = (c: GpuChip) => c.driver === 'nvidia'

// The chips an app can have: those with a driver that gives them a render
// node, and NVIDIA's.
export const appChips = (chips: GpuChip[]) => chips.filter((c) => !c.virtual && (!!c.render || isNvidia(c)))

// An entry of devices that is a graphics chip: one render node, or all.
const isRender = (src: string) => /^\/dev\/dri(\/renderD\d+)?\/?$/.test(src)
const isAll = (src: string) => /^\/dev\/dri\/?$/.test(src)

const ids = (r: Record<string, unknown>): string[] => (Array.isArray(r.device_ids) ? r.device_ids.map(String) : [])

// on: the service has the chip and the form can take it back; text: it has
// it in a way only the text can change; off: it does not have it.
export type Has = 'on' | 'text' | 'off'

export function has(s: Service, c: GpuChip, chips: GpuChip[]): Has {
  if (!isNvidia(c)) return s.devices.some((d) => isAll(deviceSource(d)) || deviceSource(d) === c.render) ? 'on' : 'off'
  if (s.nvidia) return 'text'
  const own = s.reservations.filter(isNvidiaReservation)
  if (chips.filter(isNvidia).length === 1) return own.length ? 'on' : 'off'
  if (c.uuid && own.some((r) => ids(r).includes(c.uuid!))) return 'on'
  // Cards by number, or a count of them: which ones it gets is not certain.
  return own.some((r) => !ids(r).length || ids(r).some((id) => !id.startsWith('GPU-'))) ? 'text' : 'off'
}

// groupMissing: the service has the chip but not the group that may use it,
// which an app that does not run as root needs.
export const groupMissing = (s: Service, c: GpuChip, chips: GpuChip[]) =>
  !isNvidia(c) && !!c.gid && has(s, c, chips) === 'on' && !s.groups.some((g) => String(g) === String(c.gid))

export function addGroup(s: Service, c: GpuChip) {
  if (c.gid && !s.groups.some((g) => String(g) === String(c.gid))) s.groups.push(String(c.gid))
}

export function give(s: Service, c: GpuChip, chips: GpuChip[]) {
  if (has(s, c, chips) !== 'off') return
  if (!isNvidia(c)) {
    s.devices.push(`${c.render}:${c.render}`)
    addGroup(s, c)
    return
  }
  // With video among them: without it an app has CUDA but no NVENC.
  const capabilities = ['gpu', 'compute', 'utility', 'video']
  if (chips.filter(isNvidia).length === 1) {
    s.reservations.push({ driver: 'nvidia', count: 1, capabilities })
    return
  }
  // One reservation for all cards: of two, Docker passes on the last only.
  const i = s.reservations.findIndex((r) => isNvidiaReservation(r) && ids(r).length)
  const own = s.reservations[i]
  if (isNvidiaReservation(own)) s.reservations[i] = { ...own, device_ids: [...ids(own), c.uuid] }
  else s.reservations.push({ driver: 'nvidia', device_ids: [c.uuid], capabilities })
}

export function take(s: Service, c: GpuChip, chips: GpuChip[]) {
  if (has(s, c, chips) !== 'on') return
  if (isNvidia(c)) {
    const one = chips.filter(isNvidia).length === 1
    s.reservations = s.reservations.flatMap((r) => {
      if (!isNvidiaReservation(r)) return [r]
      const others = ids(r).filter((id) => id !== c.uuid)
      if (one || !others.length) return []
      return [others.length === ids(r).length ? r : { ...r, device_ids: others }]
    })
    return
  }
  // /dev/dri is every chip: what stays are the nodes of the others.
  const rest = appChips(chips).filter((o) => !isNvidia(o) && o.slot !== c.slot)
  s.devices = s.devices.flatMap((d) => {
    const src = deviceSource(d)
    if (isAll(src)) return rest.map((o) => `${o.render}:${o.render}`)
    return src === c.render ? [] : [d]
  })
  // The group goes with the last chip. Others, such as video (which TV
  // tuners use too), are not this form's to take.
  if (!s.devices.some((d) => isRender(deviceSource(d)))) s.groups = s.groups.filter((g) => String(g) !== String(c.gid))
}

// Render nodes the file names that this NAS does not have: Docker does not
// start an app with one.
export function missingNodes(s: Service, chips: GpuChip[]): string[] {
  const here = chips.map((c) => c.render)
  return s.devices.map(deviceSource).filter((src) => isRender(src) && (isAll(src) ? !here.some(Boolean) : !here.includes(src)))
}

export function removeDevice(s: Service, src: string) {
  s.devices = s.devices.filter((d) => deviceSource(d) !== src)
}

// uses says whether a device of Stack.graphics is this chip.
export function uses(device: string, c: GpuChip, chips: GpuChip[]): boolean {
  if (!isNvidia(c)) return !!c.render && (device === c.render || device === '/dev/dri')
  if (device.startsWith('/dev/')) return false
  return device === 'nvidia' || device === c.uuid || chips.filter(isNvidia).length === 1
}

// alsoSet are the keys of a service the form does not show: devices and
// groups that are only there for a graphics chip are in its Graphics part.
export function alsoSet(s: Service, chips: GpuChip[]): string[] {
  const gids = chips.map((c) => String(c.gid ?? ''))
  return s.other.filter((k) => {
    if (k === 'devices') return !s.devices.every((d) => isRender(deviceSource(d)))
    if (k === 'group_add') return !s.groups.every((g) => gids.includes(String(g)))
    return true
  })
}
