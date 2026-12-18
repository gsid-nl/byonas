import type { Disk, Vdev, ZPool } from './api'

// The disks of a pool as people know them: by kernel name while connected,
// and by model and serial number always, so that the right one is pulled out.

// diskOf finds the disk a leaf sits on: by the guid byonasd found on the
// disk, whatever path zpool knows it by (a pool TrueNAS made uses
// by-partuuid, which says nothing about the disk); else by its stable id
// (ata-..., nvme-..., with -partN when it is a partition) or kernel name
// (sda, sda1). Undefined when the disk is not connected.
export function diskOf(v: Vdev, disks?: Disk[]): Disk | undefined {
  if (v.children?.length) return undefined
  const byGuid = v.guid && disks?.find((d) => d.used_by.some((u) => u.guid === v.guid))
  if (byGuid) return byGuid
  const base = (v.path ?? v.name).split('/').pop() ?? ''
  const id = base.replace(/-part\d+$/, '')
  return disks?.find((d) => d.id === id || d.name === base || d.used_by.some((u) => u.device === base))
}

// fromId reads model and serial number from a /dev/disk/by-id name, which
// is all there is to go on once a disk is gone: ata-WDC_WD40EFRX-68N32N0_WD-WCC7K1234567
// is model WDC WD40EFRX-68N32N0, serial WD-WCC7K1234567. wwn- and eui. names
// hold neither.
export function fromId(path?: string): { model: string; serial: string } | undefined {
  const base = (path ?? '').split('/').pop()?.replace(/-part\d+$/, '') ?? ''
  const m = /^(?:ata|nvme|scsi-[0-9A-Z]*ATA|scsi-SATA|usb)-(.+)_([^_]+)$/.exec(base)
  if (!m || m[1].startsWith('eui.')) return undefined
  return { model: m[1].replace(/_/g, ' '), serial: m[2].replace(/-\d+:\d+$/, '') }
}

// identity is a leaf's model and serial number in words, from the disk
// itself when it is there, from its by-id name otherwise.
export function identity(v: Vdev, disks?: Disk[]): string {
  const d = diskOf(v, disks)
  const m = d?.model || d?.serial ? { model: d.model ?? '', serial: d.serial ?? '' } : fromId(v.path)
  if (!m) return ''
  return [m.model, m.serial && `serial ${m.serial}`].filter(Boolean).join(', ')
}

// gone: the leaf's disk is not connected (or not answering). zpool status
// -j says CANT_OPEN where its text says UNAVAIL.
export const gone = (v: Vdev) => ['UNAVAIL', 'CANT_OPEN', 'REMOVED', 'FAULTED'].includes(v.state ?? '')

// replaceable returns the disks of a pool that can be replaced: every disk
// that is not being replaced already, except a hot spare that stands in for
// a failed disk (replace that disk instead). byonasd checks it again.
export function replaceable(vdevs: Vdev[]): Vdev[] {
  const spares = vdevs.filter((v) => v.type === 'spares').flatMap((v) => leaves(v.children ?? []))
  const standIn = new Set(spares.filter((v) => v.state === 'INUSE').map((v) => v.guid))
  const walk = (vs: Vdev[]): Vdev[] =>
    vs.flatMap((v) => {
      if (v.type === 'replacing') return []
      if (v.children?.length) return walk(v.children)
      return v.guid && !standIn.has(v.guid) ? [v] : []
    })
  return walk(vdevs)
}

// roleOf says what a disk of a pool is for: a read cache, a hot spare, or
// data (logs included), which zpool replace handles.
export function roleOf(vdevs: Vdev[], guid: string): 'cache' | 'spare' | 'data' {
  for (const v of vdevs) {
    if ((v.type === 'cache' || v.type === 'spares') && leaves(v.children ?? []).some((c) => c.guid === guid)) {
      return v.type === 'cache' ? 'cache' : 'spare'
    }
  }
  return 'data'
}

// spareNeeds is the size a hot spare must have to stand in for every data
// and log disk of the pool.
export const spareNeeds = (vdevs: Vdev[]) =>
  Math.max(0, ...leaves(vdevs.filter((v) => v.type !== 'cache' && v.type !== 'spares')).map((v) => v.replace_size ?? 0))

// leaves are all disks of a pool, in groups or not.
export const leaves = (vdevs: Vdev[]): Vdev[] => vdevs.flatMap((v) => (v.children?.length ? leaves(v.children) : [v]))

// troubled: a disk of the pool counted errors or dropped out, which zpool
// clear forgets once the cause is gone.
export const troubled = (vdevs: Vdev[]) => leaves(vdevs).some((v) => gone(v) || v.read_errors + v.write_errors + v.checksum_errors > 0)

// parentOf returns the group a disk of the pool is in (mirror, raidz,
// replacing, spare, or the cache, logs or spares group), or undefined for a
// disk on its own at the top.
export function parentOf(vdevs: Vdev[], guid?: string, parent?: Vdev): Vdev | undefined {
  for (const v of vdevs) {
    if (!v.children?.length) {
      if (v.guid === guid) return parent
      continue
    }
    const p = parentOf(v.children, guid, v)
    if (p) return p
  }
  return undefined
}

// ancestors are the groups a disk of the pool is in, from the top down.
function ancestors(vdevs: Vdev[], guid?: string, above: Vdev[] = []): Vdev[] | undefined {
  for (const v of vdevs) {
    if (!v.children?.length) {
      if (v.guid === guid) return above
      continue
    }
    const a = ancestors(v.children, guid, [...above, v])
    if (a) return a
  }
  return undefined
}

// copies: the pool keeps another copy of what is on this disk (a mirror or
// RAID-Z), so it can come out before the new one goes in. A disk on its
// own, one of a stripe, or a single log disk holds the only copy. A group
// that replaces it, or a spare standing in, does not count.
export function copies(vdevs: Vdev[], guid?: string): boolean {
  const groups = (ancestors(vdevs, guid) ?? []).filter((g) => g.type !== 'replacing' && g.type !== 'spare')
  const g = groups[groups.length - 1]
  return !!g && !['cache', 'logs', 'spares'].includes(g.type)
}

// withParent finds the disk or group with guid, and the group it is in
// (undefined at the top of the pool).
function withParent(vdevs: Vdev[], guid: string, parent?: Vdev): [Vdev, Vdev | undefined] | undefined {
  for (const v of vdevs) {
    if (v.guid === guid) return [v, parent]
    const found = withParent(v.children ?? [], guid, v)
    if (found) return found
  }
  return undefined
}

// How a disk or group can leave a pool, as byonasd decides it (it checks
// again): detach (a disk out of a mirror), remove (a cache, log or spare at
// once), evacuate (a data group or disk, after ZFS copied its data to the
// rest of the pool), or undefined when it cannot.
export type RemoveHow = 'detach' | 'remove' | 'evacuate'

export function removeHow(pool: ZPool, guid?: string): RemoveHow | undefined {
  if (!guid || pool.removal?.state === 'SCANNING' || pool.health === 'SUSPENDED') return undefined
  const found = withParent(pool.vdevs, guid)
  if (!found) return undefined
  const [v, parent] = found
  const leaf = !v.children?.length
  const ptype = parent?.type ?? ''
  if (ptype === 'replacing' || ptype === 'spare') return undefined
  if (ptype === 'spares' && v.state === 'INUSE') return undefined
  if (['cache', 'spares', 'logs'].includes(ptype)) return 'remove'
  if (leaf && ptype === 'mirror') return parent!.children!.some((c) => c.guid !== v.guid && c.state === 'ONLINE') ? 'detach' : undefined
  if (leaf ? ptype !== '' : v.type !== 'mirror') return undefined
  const data = pool.vdevs.filter((d) => !['logs', 'cache', 'spares', 'special', 'dedup'].includes(d.type))
  if (data.length < 2 || data.some((d) => d.children?.length && d.type !== 'mirror')) return undefined
  return 'evacuate'
}

// siblings are the other disks of the mirror a disk is in.
export function siblings(pool: ZPool, guid: string): Vdev[] {
  const found = withParent(pool.vdevs, guid)
  return found?.[1]?.children?.filter((c) => c.guid !== guid) ?? []
}

// parentName is the name of the group a disk or group is in, "" at the top.
export const parentName = (pool: ZPool, guid: string) => withParent(pool.vdevs, guid)?.[1]?.name ?? ''

// findVdev returns the disk or group with guid.
export const findVdev = (pool: ZPool, guid: string) => withParent(pool.vdevs, guid)?.[0]
