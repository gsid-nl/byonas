// What each storage choice is good and bad at, in plain words, so the
// settings can show it next to the choice. Kept here, in one place, so the
// wording stays the same wherever a choice appears.

import type { Vdev } from './api'

export interface Choice {
  value: string
  name: string
  summary: string
  pros: string[]
  cons: string[]
  best?: string // when to pick it
}

export interface Topic {
  title: string
  intro: string
  choices: Choice[]
  note?: string
}

export const LAYOUTS: Topic = {
  title: 'Pool layouts',
  intro:
    'How disks are joined decides how many may fail, how much space is left for data and how the pool can grow. ' +
    'A pool keeps its layout: changing it later means moving the data to a new pool.',
  choices: [
    {
      value: 'stripe',
      name: 'Stripe (no redundancy)',
      summary: 'Every disk adds its full size.',
      pros: ['All space is usable', 'Fastest for the number of disks', 'Grows by one disk at a time'],
      cons: [
        'One failing disk loses the whole pool',
        'Checksums still find damaged data, but there is no second copy to repair it from',
      ],
      best: 'Scratch space, or data that also lives somewhere else.',
    },
    {
      value: 'mirror',
      name: 'Mirror',
      summary: 'Each disk holds the same data as its partner.',
      pros: [
        'Fast, also for many small reads and writes (apps, databases, VMs)',
        'A rebuild copies only from the partner: quick and light on the other disks',
        'Grows by adding another pair, or by replacing both disks with bigger ones',
        'A single disk can become a mirror later by attaching a second one',
      ],
      cons: [
        'Half of the raw space (a third with three-way mirrors)',
        'With several pairs, losing both disks of one pair loses the pool',
      ],
      best: 'Two disks, or a pool that should stay fast and grow two disks at a time.',
    },
    {
      value: 'raidz1',
      name: 'RAID-Z1',
      summary: 'One disk worth of parity, spread over all disks.',
      pros: ['All but one disk of space', 'Works from 3 disks', 'Can grow one disk at a time (OpenZFS 2.3, Debian 13)'],
      cons: [
        'Only one disk may fail',
        'A rebuild reads every other disk in full; on large disks that takes a day or more, and a second failure in that time loses the pool',
        'Small random reads and writes are as fast as one disk',
      ],
      best: 'Three to five disks of modest size, with a backup of what matters.',
    },
    {
      value: 'raidz2',
      name: 'RAID-Z2',
      summary: 'Two disks worth of parity.',
      pros: [
        'Any two disks may fail',
        'Safe through the long rebuild of a large disk',
        'All but two disks of space; can grow one disk at a time (OpenZFS 2.3)',
      ],
      cons: ['Two disks of parity: costly with few disks (4 disks give half, like mirrors)', 'Small random I/O as fast as one disk'],
      best: 'Most home NAS builds: 5 to 10 large disks.',
    },
    {
      value: 'raidz3',
      name: 'RAID-Z3',
      summary: 'Three disks worth of parity.',
      pros: ['Any three disks may fail', 'For very wide groups or very large disks'],
      cons: ['Three disks of parity', 'Worth it only from about 8 disks'],
      best: 'Wide groups of large disks where a rebuild takes days.',
    },
    {
      value: 'draid',
      name: 'dRAID',
      summary: 'RAID-Z with spare space built into every disk.',
      pros: ['A rebuild writes to all disks at once: much faster than RAID-Z', 'Made for many disks'],
      cons: [
        'Fixed stripe width wastes space on small files',
        'Cannot grow by single disks',
        'Overkill below about 20 disks',
      ],
      best: 'Large arrays with tens of disks.',
    },
  ],
  note: 'Whatever the layout: a pool is not a backup. Redundancy keeps it running when a disk fails; it does not undo a deletion or survive a fire.',
}

// layoutKind is the layout of a pool's data groups, as a LAYOUTS value; ''
// for a mix.
export function layoutKind(vdevs: Vdev[]): string {
  const data = vdevs.filter((v) => !['logs', 'cache', 'spares'].includes(v.type))
  const kinds = new Set(
    data.map((v) => {
      if (!v.children?.length) return 'stripe'
      if (v.type === 'mirror') return 'mirror'
      if (v.type === 'draid' || v.name.startsWith('draid')) return 'draid'
      const m = /^raidz(\d)?/.exec(v.name)
      return m ? `raidz${m[1] ?? 1}` : v.type
    }),
  )
  return kinds.size === 1 ? [...kinds][0] : ''
}

// dataDisks counts the disks (or files) that hold a pool's data.
export function dataDisks(vdevs: Vdev[]): number {
  const leaves = (v: Vdev): number => (v.children?.length ? v.children.reduce((n, c) => n + leaves(c), 0) : 1)
  return vdevs.filter((v) => !['logs', 'cache', 'spares'].includes(v.type)).reduce((n, v) => n + leaves(v), 0)
}

// layoutFacts says what each layout would give with n disks of the same
// size: how many may fail and how much is usable.
export function layoutFacts(n: number): Record<string, string[]> {
  const of = (k: number) => `Space: ${k} of ${n} disks`
  const facts: Record<string, string[]> = {}
  facts.stripe = ['None may fail', of(n)]
  facts.mirror =
    n >= 2
      ? n % 2 === 0
        ? [n === 2 ? '1 may fail' : `1 per pair may fail (${n / 2} pairs)`, of(n / 2)]
        : [`Needs an even number of disks for pairs`, n === 3 ? 'or one three-way mirror: 2 may fail, space 1 of 3' : '']
      : ['Needs at least 2 disks']
  const raidz = (p: number) => (n >= p + 2 ? [`${p} may fail`, of(n - p)] : [`Needs at least ${p + 2} disks`])
  facts.raidz1 = raidz(1)
  facts.raidz2 = raidz(2)
  facts.raidz3 = raidz(3)
  facts.draid = n >= 10 ? ['As RAID-Z, plus spare space'] : ['Pointless with so few disks']
  for (const k in facts) facts[k] = facts[k].filter(Boolean)
  return facts
}

export const COMPRESSION: Topic = {
  title: 'Compression',
  intro: 'ZFS compresses each block as it is written and unpacks it on reading; programs never notice.',
  choices: [
    {
      value: 'lz4',
      name: 'lz4',
      summary: 'Fast and light: the usual choice.',
      pros: [
        'So fast that reading compressed data is often quicker than reading more of the disk',
        'Gives up at once on data that does not compress, so it costs next to nothing there',
      ],
      cons: ['Compresses less than zstd'],
      best: 'Everything, unless there is a reason for another.',
    },
    {
      value: 'zstd',
      name: 'zstd',
      summary: 'Smaller, for a little more CPU.',
      pros: ['Clearly smaller than lz4 for documents, logs, source code, databases and VM disks'],
      cons: ['More CPU when writing', 'No gain on photos, video, music or archives: they are compressed already'],
      best: 'Datasets with documents, backups of other machines, logs.',
    },
    {
      value: 'on',
      name: 'on',
      summary: 'The default algorithm, which is lz4 on current OpenZFS.',
      pros: ['Follows what OpenZFS thinks is best'],
      cons: ['Less clear than naming lz4'],
    },
    {
      value: 'gzip',
      name: 'gzip',
      summary: 'Small but slow.',
      pros: ['Compresses well'],
      cons: ['Much slower than zstd, which compresses as well or better'],
      best: 'Only for pools that already use it.',
    },
    {
      value: 'zle',
      name: 'zle',
      summary: 'Only squeezes out runs of zeros.',
      pros: ['Almost no CPU'],
      cons: ['lz4 does the same and more, at nearly the same cost'],
    },
    {
      value: 'off',
      name: 'off',
      summary: 'Stores every block as is.',
      pros: ['None that matter'],
      cons: ['Wastes space, even on media: compression also trims the padding in the last block of each file'],
    },
  ],
}

export const ATIME: Topic = {
  title: 'Access times',
  intro: 'Whether ZFS writes down when a file was last read.',
  choices: [
    {
      value: 'off',
      name: 'off',
      summary: 'Reading stays reading.',
      pros: ['No writes when files are read', 'Disks can sleep while files are read from cache', 'Snapshots stay smaller'],
      cons: ['Programs cannot see when a file was last opened (almost nothing on a NAS asks)'],
      best: 'Nearly every dataset on a NAS.',
    },
    {
      value: 'on',
      name: 'on',
      summary: 'Every read also writes the time of reading.',
      pros: ['For the few programs that need it, such as some mail tools and clean-up scripts'],
      cons: ['Each read becomes a small write: more disk activity, snapshots grow'],
    },
  ],
}

export const QUOTA: Topic = {
  title: 'Quota',
  intro: 'All datasets in a pool share its free space.',
  choices: [
    {
      value: 'none',
      name: 'No quota',
      summary: 'The dataset may use all free space.',
      pros: ['Space goes where it is needed, nothing to keep up to date'],
      cons: ['One dataset that fills up (downloads, a camera, a runaway log) stops writes for all others'],
    },
    {
      value: 'quota',
      name: 'Quota',
      summary: 'A ceiling for this dataset and the ones inside it.',
      pros: ['Protects the rest of the pool from this dataset'],
      cons: [
        'At the ceiling, writes fail, also for apps that do not expect it',
        'Snapshots count towards it: deleting files may not free space while snapshots hold them',
      ],
    },
  ],
}

export const SNAPSHOTS: Topic = {
  title: 'Automatic snapshots',
  intro:
    'A snapshot is the dataset as it was at that moment. Taking one is instant and costs nothing; it only grows as files change or are deleted afterwards.',
  choices: [
    {
      value: 'standard',
      name: 'Standard',
      summary: 'A day by the hour, two weeks by the day, two months by the week, a year by the month.',
      pros: ['Undo a mistake or a ransomware attack up to a year back', 'Enough recent points to lose at most an hour of work'],
      cons: ['A deleted file keeps its space until the last snapshot holding it is gone (up to a year)'],
      best: 'Documents, photos, anything made by people.',
    },
    {
      value: 'custom',
      name: 'Custom',
      summary: 'Choose how many of each to keep.',
      pros: ['Fewer for data that changes a lot, more for data that matters most'],
      cons: ['Datasets that churn (downloads, VM disks, cameras) can hold a lot of space in snapshots'],
    },
    {
      value: 'off',
      name: 'Off',
      summary: 'No automatic snapshots here, nor in the datasets inside.',
      pros: ['No space held by old versions'],
      cons: ['A deleted or overwritten file is gone, unless a backup has it'],
      best: 'Data that is easy to get again: downloads, caches, media from elsewhere.',
    },
  ],
  note: 'Snapshots live in the same pool: if the pool is lost, so are they. They are not a backup.',
}

export const SELFTEST: Topic = {
  title: 'Self-tests',
  intro: 'The disk runs the test by itself; it stays in use meanwhile.',
  choices: [
    {
      value: 'short',
      name: 'Short test',
      summary: 'Checks the electronics and a small part of the surface.',
      pros: ['Done in minutes', 'Cheap enough to run every week'],
      cons: ['Does not look at most of the surface: bad areas elsewhere stay unnoticed'],
    },
    {
      value: 'long',
      name: 'Long test',
      summary: 'Reads the whole surface.',
      pros: ['Finds unreadable sectors before data is needed from them'],
      cons: ['Takes hours on large hard disks, and slows the disk meanwhile', 'A disk that goes to sleep may stop the test'],
      best: 'Once a month, and before trusting a used or new disk.',
    },
  ],
}

export const NOZFS: Topic = {
  title: 'ZFS or classic RAID',
  intro: 'byonas works with ZFS pools; Linux RAID (mdadm) with ext4 or XFS is shown, not managed.',
  choices: [
    {
      value: 'zfs',
      name: 'ZFS',
      summary: 'RAID, file system and volume manager in one.',
      pros: [
        'A checksum on every block: damage is found and repaired from the other copy',
        'Snapshots, compression and datasets with their own settings',
        'Scrubs check every block regularly',
      ],
      cons: [
        'A kernel module outside Linux itself (DKMS on Debian), rebuilt at kernel updates',
        'Likes memory for its cache, though it gives it back',
      ],
      best: 'A NAS holding data that matters.',
    },
    {
      value: 'mdadm',
      name: 'mdadm with ext4 or XFS',
      summary: 'Linux software RAID with a classic file system on top.',
      pros: ['Part of Linux itself, simple and well known', 'Can grow one disk at a time, and change RAID level'],
      cons: [
        'No checksums: silently damaged data is not noticed, and a rebuild copies it',
        'No snapshots or compression without extra layers (LVM)',
      ],
    },
  ],
}
