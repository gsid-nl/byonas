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
    'A pool keeps its layout: changing it later means moving the data to a new pool. It can grow, though; how depends on the layout.',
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

// How a pool can grow, for a pool of the given layout (a layoutKind value)
// whose groups have width disks each.
export function growTopic(kind: string, width: number): Topic {
  const all: Record<string, Choice> = {
    disk: {
      value: 'disk',
      name: 'Add a disk',
      summary: 'One more disk next to the others, without redundancy.',
      pros: ['All of its space is added', 'Quick: nothing is copied'],
      cons: [
        'Still none may fail, and now one more disk can take the whole pool with it',
        'Data already there stays where it is; new data spreads over the new disk',
      ],
      best: 'Scratch space that needs room.',
    },
    attach:
      kind === 'mirror'
        ? {
            value: 'attach',
            name: 'Widen a mirror',
            summary: 'One more disk in an existing mirror.',
            pros: ['One more disk of that mirror may fail', 'Reads get faster'],
            cons: ['Adds no space', 'The new disk must be at least as large as the others'],
            best: 'Extra safety for data that matters most.',
          }
        : {
            value: 'attach',
            name: 'Make a disk a mirror',
            summary: 'Attach a second disk to one of the disks in the pool.',
            pros: ['That disk may then fail without losing data', 'ZFS copies the data to the new disk in the background'],
            cons: ['Adds no space', 'The new disk must be at least as large'],
            best: 'Making a single-disk pool safe.',
          },
    pair: {
      value: 'pair',
      name: 'Add a mirror pair',
      summary: `${width} new disks as a mirror next to the existing ones.`,
      pros: ['Adds the space of one disk', 'More mirrors share the work: faster'],
      cons: [
        `Needs ${width} disks at once`,
        'If all disks of any one mirror fail, the whole pool is lost',
        'Data already there is not moved; new data goes mostly to the new pair',
      ],
      best: 'Pools of mirrors: this is how they grow.',
    },
    expand: {
      value: 'expand',
      name: 'Expand RAID-Z by one disk',
      summary: 'Attach a disk to a RAID-Z group (OpenZFS 2.3).',
      pros: ['Grows the pool one disk at a time', 'As many disks may fail as before'],
      cons: [
        'Takes hours: all data is spread out again, and the pool is slower meanwhile',
        'Data written before keeps its old share of parity until it is rewritten, so the gain is a little less than a disk',
        'Cannot be undone',
      ],
      best: 'Growing a RAID-Z pool without buying a whole new group.',
    },
    group: {
      value: 'group',
      name: 'Add a RAID-Z group',
      summary: `${width} new disks as a second group like the first.`,
      pros: ['Adds the new group\'s space minus its parity', 'Two groups work side by side: faster'],
      cons: [
        `Needs ${width} disks at once`,
        'Parity again for the new group',
        'If either group loses more disks than its parity allows, the whole pool is lost',
      ],
    },
    cache: {
      value: 'cache',
      name: 'Add a cache disk',
      summary: 'A fast SSD that keeps often-read data (L2ARC).',
      pros: ['Reads that no longer fit in memory can come from the SSD', 'Can be removed any time; losing it loses nothing'],
      cons: [
        'Uses some memory for its index, memory that would otherwise cache data itself',
        'Seldom helps on a home NAS: memory does most of the work, and media is read once',
      ],
      best: 'Many people reading the same data that does not fit in memory.',
    },
    log: {
      value: 'log',
      name: 'Add a log disk',
      summary: 'A fast SSD for writes that must be safe at once (SLOG).',
      pros: ['Speeds up synchronous writes: NFS, databases, VMs'],
      cons: [
        'No help for ordinary writes, such as copying files over SMB',
        'Wants an SSD with power-loss protection; choose two disks to mirror it, so a crash cannot lose the last seconds of writes',
      ],
      best: 'NFS shares or VMs on spinning disks.',
    },
    spare: {
      value: 'spare',
      name: 'Add a hot spare',
      summary: 'A disk that waits until another one fails.',
      pros: ['ZFS starts the rebuild onto it as soon as a disk fails, without waiting for you'],
      cons: ['The disk stands idle until then', 'With RAID-Z, the same disk is often better spent on more parity (RAID-Z2)'],
      best: 'Pools nobody can look after quickly.',
    },
  }
  const ways =
    kind === 'stripe'
      ? ['attach', 'disk', 'cache', 'log']
      : kind === 'mirror'
        ? ['pair', 'attach', 'spare', 'cache', 'log']
        : kind.startsWith('raidz')
          ? ['expand', 'group', 'spare', 'cache', 'log']
          : ['spare', 'cache', 'log']
  return {
    title: 'How to grow it',
    intro: 'What a pool can take depends on its layout. The disks you add are erased.',
    choices: ways.map((w) => all[w]),
  }
}

export const RESTART: Topic = {
  title: 'Restart',
  intro: 'What Docker does when the app stops by itself, or the NAS starts.',
  choices: [
    {
      value: 'unless-stopped',
      name: 'unless-stopped',
      summary: 'Starts again after a crash or a reboot, unless you stopped it.',
      pros: ['Survives crashes and reboots', 'An app you stopped stays stopped'],
      cons: ['A crash loop keeps restarting (the Problems filter shows it)'],
      best: 'Almost every app.',
    },
    {
      value: 'always',
      name: 'always',
      summary: 'Starts again after a crash or a reboot, also when you had stopped it.',
      pros: ['The app is always up'],
      cons: ['An app you stopped comes back after a reboot or a Docker restart'],
    },
    {
      value: 'on-failure',
      name: 'on-failure',
      summary: 'Starts again only when it stops with an error.',
      pros: ['A task that finishes normally stays finished'],
      cons: ['Meant for one-off jobs, not for apps that should keep running'],
    },
    {
      value: 'no',
      name: 'no',
      summary: 'Never starts again by itself.',
      pros: ['Full control by hand'],
      cons: ['After a crash or a reboot the app stays down until you start it'],
    },
  ],
}

export const TAG: Topic = {
  title: 'Version',
  intro: 'The part after the colon in the image name says which version runs.',
  choices: [
    {
      value: 'latest',
      name: 'latest (or no tag)',
      summary: 'Follows the newest version with every Update.',
      pros: ['Update always brings the newest version', 'Nothing to change by hand'],
      cons: ['An update can bring breaking changes without warning', 'The file does not say which version runs (the Version column does)'],
      best: 'Apps that update smoothly, such as most linuxserver.io images.',
    },
    {
      value: 'pinned',
      name: 'A fixed version',
      summary: 'Stays on the version named, such as 1.27 or 10.10.3.',
      pros: ['Nothing changes until you change the tag', 'Going back is changing the tag back'],
      cons: [
        'Newer versions need an edit of the file',
        'Fixes arrive only within what the tag allows: 1.27 still gets 1.27.x, 1.27.3 gets nothing',
      ],
      best: 'Databases, and apps whose updates need care.',
    },
  ],
}

// tagKind says whether an image name follows the newest version.
export function tagKind(image: string): string {
  const last = image.slice(image.lastIndexOf('/') + 1)
  if (last.includes('@')) return 'pinned'
  const tag = last.includes(':') ? last.slice(last.indexOf(':') + 1) : ''
  return !tag || tag === 'latest' || tag === 'stable' || tag === 'release' ? 'latest' : 'pinned'
}

export const NFS_WHO: Topic = {
  title: 'Who',
  intro: 'Which machines may mount the share.',
  choices: [
    {
      value: 'network',
      name: 'A network',
      summary: 'Every machine in a network, such as 192.168.1.0/24.',
      pros: ['Simple: every computer at home can mount it'],
      cons: [
        'Also guests and smart devices on that network',
        'NFS believes what a machine says about its users: anyone with root on a machine there can act as any user',
      ],
      best: 'A home network with only your own machines on it.',
    },
    {
      value: 'host',
      name: 'One machine',
      summary: 'Only the machine with this address or name.',
      pros: ['Nothing else can mount the share'],
      cons: ['An address that changes (DHCP) locks the machine out: give it a fixed one', 'A name must resolve to it on the NAS'],
      best: 'A media player, a backup server.',
    },
    {
      value: 'everyone',
      name: 'Everyone (*)',
      summary: 'Any machine that can reach the NAS.',
      pros: ['Nothing to fill in'],
      cons: ['Any network the NAS is on can mount it', 'If the NAS can be reached from the internet, so can the share'],
      best: 'Only behind a firewall that already limits who reaches the NAS.',
    },
  ],
}

// whoKind says what kind of client a host entry is.
export const whoKind = (host: string) => (host === '*' ? 'everyone' : host.includes('/') || host.includes('*') ? 'network' : 'host')

export const NFS_ACCESS: Topic = {
  title: 'Access',
  intro: '',
  choices: [
    {
      value: 'rw',
      name: 'Read and write',
      summary: 'Clients can add, change and delete files.',
      pros: ['The share works like a disk of their own'],
      cons: ['A mistake or ransomware on a client reaches the share too: snapshots are the way back'],
    },
    {
      value: 'ro',
      name: 'Read only',
      summary: 'Clients can read, not change.',
      pros: ['Nothing on a client can damage the files: right for media and archives'],
      cons: ['Adding files goes another way: another share, or on the NAS itself'],
    },
  ],
}

export const NFS_SQUASH: Topic = {
  title: 'Users',
  intro: '',
  choices: [
    {
      value: 'root_squash',
      name: 'Root becomes nobody',
      summary: 'Users keep their own id; only root on a client loses its power (the default).',
      pros: ['Root on a client cannot change everyone\'s files'],
      cons: ['User ids must match between the NAS and the clients for owners to make sense'],
      best: 'Almost every share.',
    },
    {
      value: 'all_squash',
      name: 'Everyone is one user',
      summary: 'Every client user works as one user of the NAS.',
      pros: ['No user ids to keep alike between machines', 'Good for a shared folder everyone drops files in'],
      cons: ['All files get one owner: the NAS cannot tell clients apart'],
    },
    {
      value: 'no_root_squash',
      name: 'Root stays root',
      summary: 'Root on a client is root on the share.',
      pros: ['Needed by some backup tools and virtual machine hosts'],
      cons: ['Anyone with root on an allowed machine owns the share, and can plant programs that run as root'],
      best: 'One trusted machine, never a whole network.',
    },
  ],
}

export const NFS_WRITES: Topic = {
  title: 'Writes',
  intro: '',
  choices: [
    {
      value: 'sync',
      name: 'sync',
      summary: 'The NAS confirms a write once it is on disk (the default).',
      pros: ['A crash or power cut of the NAS loses nothing a client was told is saved'],
      cons: ['Slower writes, much so on spinning disks without a log device'],
    },
    {
      value: 'async',
      name: 'async',
      summary: 'The NAS confirms a write before it is on disk.',
      pros: ['Much faster writes'],
      cons: ['A crash or power cut of the NAS loses recent writes the clients think are saved, without telling them'],
      best: 'Data that is easy to make again.',
    },
  ],
}

export const MAIL_SECURITY: Topic = {
  title: 'Security',
  intro: '',
  choices: [
    {
      value: 'starttls',
      name: 'STARTTLS (587)',
      summary: 'Connects on port 587 and switches to encryption before logging in.',
      pros: ['What most providers ask for: Gmail, Microsoft 365, most web hosts', 'When the server does not offer it, msmtp stops instead of sending the password in the clear'],
      cons: ['Port 587 is blocked on a few networks'],
      best: 'Almost every mail account.',
    },
    {
      value: 'tls',
      name: 'TLS (465)',
      summary: 'Encrypted from the first byte, on port 465. Also called SSL or SMTPS.',
      pros: ['Nothing goes in the clear, not even the greeting'],
      cons: ['Not every server offers it'],
    },
    {
      value: 'off',
      name: 'None (25)',
      summary: 'No encryption, and usually no login.',
      pros: ['For a mail relay in your own network, such as another server that sends on'],
      cons: ['Anything on the way can read the mail, and a password', 'Providers refuse it, and many networks block port 25'],
      best: 'Only a relay inside your own network.',
    },
  ],
}

export const SCRUB_MAIL: Topic = {
  title: 'Scrub results',
  intro: '',
  choices: [
    {
      value: 'always',
      name: 'Every scrub',
      summary: 'A mail after every finished scrub, also when all is well.',
      pros: ['You see that scrubs really run: a month without that mail says something stopped'],
      cons: ['A mail per pool a month that usually says nothing is wrong'],
      best: 'Most NAS owners: one mail a month is little.',
    },
    {
      value: 'problems',
      name: 'Only problems',
      summary: 'A mail only when a scrub found errors or the pool is not healthy.',
      pros: ['Every mail that comes needs you'],
      cons: ['Silence looks the same whether scrubs run or not: look at the last scrub on the Storage tab now and then'],
    },
  ],
}

export const UPDATE_SCOPE: Topic = {
  title: 'Install',
  intro: 'Debian stable only takes fixes: an update makes a package safer or less buggy, never different to use.',
  choices: [
    {
      value: 'security',
      name: 'Security updates',
      summary: 'Only the updates Debian marks as security fixes.',
      pros: ['Closes known holes with as few changes as possible'],
      cons: ['Other fixes wait, such as those of the next point release'],
    },
    {
      value: 'all',
      name: 'All updates',
      summary: 'Everything newer in the stable release, security fixes included.',
      pros: ['The machine is fully up to date, kernel included'],
      cons: [
        'More changes at once; Docker restarts when it is updated, and the apps with it',
        'A new kernel needs a reboot, and ZFS must be built for it first',
      ],
      best: 'Every month or so, at a quiet moment.',
    },
  ],
}

export const AUTO_UPDATES: Topic = {
  title: 'Automatic security updates',
  intro: '',
  choices: [
    {
      value: 'on',
      name: 'Automatic',
      summary: 'unattended-upgrades installs the security updates by itself, once a day.',
      pros: ['Holes are closed within a day, also when nobody looks'],
      cons: ['An update may restart a service while it is busy', 'It does not reboot: a new kernel still waits for you'],
      best: 'A NAS that is on all the time.',
    },
    {
      value: 'off',
      name: 'By hand',
      summary: 'Updates wait until you install them here.',
      pros: ['Nothing changes unless you choose it'],
      cons: ['Security fixes wait until you look'],
    },
  ],
}

export const BYONAS_CHECK: Topic = {
  title: 'Look for a new byonas',
  intro: '',
  choices: [
    {
      value: 'on',
      name: 'Every day',
      summary: 'byonas asks GitHub once a day which release is the newest, and says so here and on the Overview.',
      pros: ['You hear about a new version, and its fixes, without looking for it'],
      cons: ['GitHub sees the address of your connection once a day; nothing about the NAS is sent'],
      best: 'Most NASes. Installing always waits for you.',
    },
    {
      value: 'off',
      name: 'Only when you ask',
      summary: 'byonas looks when you press Check for updates.',
      pros: ['The NAS asks nothing on its own'],
      cons: ['A fix for byonas itself waits until you look'],
    },
  ],
}

export const SMB_WHO: Topic = {
  title: 'Who',
  intro: 'Who may open the share. SMB asks for an account name and its Samba password: Samba keeps its own passwords, apart from the Linux login.',
  choices: [
    {
      value: 'all',
      name: 'Every Samba account',
      summary: 'Every account that has a Samba password.',
      pros: ['Nothing to keep up: an account that gets a Samba password can use the share'],
      cons: ['A Samba password given for another share opens this one too'],
      best: 'A household where everyone may see everything.',
    },
    {
      value: 'some',
      name: 'Only these accounts',
      summary: 'Only the accounts and groups picked here.',
      pros: ['Other accounts do not even see the files'],
      cons: ['A new member of the household has to be added here as well, unless you name a group'],
      best: 'Private folders, backups of one machine.',
    },
  ],
  note: 'Samba also checks the folder\'s own permissions: an account named here still needs Linux read (and write) rights on the files.',
}

export const SMB_VISIBLE: Topic = {
  title: 'Listed',
  intro: '',
  choices: [
    {
      value: 'shown',
      name: 'Listed',
      summary: 'The share shows up when someone browses the NAS.',
      pros: ['Easy to find from Windows Explorer, the macOS Finder or a phone'],
      cons: ['Everyone on the network sees that it exists, even without access'],
    },
    {
      value: 'hidden',
      name: 'Not listed',
      summary: 'Only reachable by typing its name.',
      pros: ['Keeps the list short, for shares only a backup program uses'],
      cons: ['Not a lock: anyone who knows or guesses the name gets as far as the password'],
    },
  ],
}

export const SMB_FILES: Topic = {
  title: 'Files',
  intro: 'Who owns what people save in the share, and so who may change it later.',
  choices: [
    {
      value: 'owner',
      name: 'Whoever saves them',
      summary: 'A new file belongs to the account that saved it; the others can read it, not change it.',
      pros: ['Nobody changes or deletes someone else\'s work by accident'],
      cons: ['In a folder you share, the others cannot edit, rename or delete what you saved'],
      best: 'Shares of one person, media that only one account adds to.',
    },
    {
      value: 'group',
      name: 'A group',
      summary: 'New files and folders belong to one group, and everyone in it may change them.',
      pros: ['A real shared folder: everyone in the group can edit, rename and delete everything'],
      cons: [
        'Deleting too: one person\'s mistake reaches everyone\'s files, so keep automatic snapshots on',
        'Files that were there before keep their owner and rights',
      ],
      best: 'Family photos, a documents folder the household shares.',
    },
  ],
  note: 'byonas writes force group with create mask 0664 and directory mask 0775. Files that were already there: give them to the group once, as root: chgrp -R group folder && chmod -R g+rwX folder.',
}

export const SMB_TIME_MACHINE: Topic = {
  title: 'Time Machine',
  intro: '',
  choices: [
    {
      value: 'off',
      name: 'Files',
      summary: 'A share for files, the usual kind.',
      pros: ['Works with every SMB client'],
      cons: [],
    },
    {
      value: 'on',
      name: 'Time Machine',
      summary: 'Macs back up here with Time Machine.',
      pros: ['Every Mac in the house backs up to the NAS over the network, with snapshots underneath'],
      cons: [
        'Time Machine fills whatever space it gets: give it a maximum size',
        'Keep it for backups: Time Machine writes one large bundle per Mac and expects nothing else there',
      ],
      best: 'One share for the Macs of the household, with a cap that leaves room for the rest.',
    },
  ],
  note: 'Macs find the share by themselves when avahi-daemon runs on the NAS (apt install avahi-daemon). Without it, open the share once in the Finder (Go, Connect to Server) and it shows up in Time Machine\'s settings.',
}

export const SMB_SPOTLIGHT: Topic = {
  title: 'Search from a Mac',
  intro: 'What happens when someone types in the search field of the Finder on a Mac, in a folder of this share.',
  choices: [
    {
      value: 'off',
      name: 'By the Mac',
      summary: 'The Mac goes through the folders of the share itself.',
      pros: ['Nothing to keep up to date on the NAS'],
      cons: ['Slow in a share with many files: the Mac asks for every folder over the network, at every search'],
      best: 'Small shares, and homes without a Mac.',
    },
    {
      value: 'on',
      name: 'By the NAS',
      summary: 'The NAS keeps a list of the names and answers at once: Spotlight search.',
      pros: [
        'Finds a file among hundreds of thousands right away, by any part of its name, its kind, size or date',
        'New and renamed files are in the list within seconds, however they got there',
        'Shows an account only the files it may open',
      ],
      cons: [
        'Looks at names, not at the text inside files',
        'The first time byonas goes through all folders, which keeps the disks busy for a while',
        'The list takes space on the system disk, 100 to 200 MB for a million files',
      ],
      best: 'Shares with many files that people on a Mac search in.',
    },
  ],
  note: 'A Mac that has the share open notices after it has connected again. Windows, phones and TVs search as before. Hidden files are not in the list.',
}

export const NET_V4: Topic = {
  title: 'IPv4',
  intro: 'How the port gets its IPv4 address.',
  choices: [
    {
      value: 'dhcp',
      name: 'From the router (DHCP)',
      summary: 'The router hands out the address, the gateway and the DNS servers.',
      pros: ['Nothing to type, and nothing to change when the network changes', 'A fixed lease in the router keeps the address the same'],
      cons: ['Without a running DHCP server (router off, power cut) the NAS has no address until the router is back'],
      best: 'Most homes: set a fixed lease for the NAS in the router.',
    },
    {
      value: 'static',
      name: 'Fixed',
      summary: 'The address, gateway and DNS servers are set here.',
      pros: ['Works without a DHCP server, and the address never moves'],
      cons: ['A typo cuts the NAS off (the change then goes back by itself)', 'The address must be outside the router\'s DHCP range, or two machines get it'],
      best: 'Networks without a router you control, or a direct cable between two machines.',
    },
    {
      value: 'off',
      name: 'Off',
      summary: 'No IPv4 on this port.',
      pros: ['For an IPv6-only network, or a port that only carries IPv6'],
      cons: ['Most homes still need IPv4 to reach the NAS'],
    },
  ],
}

export const NET_V6: Topic = {
  title: 'IPv6',
  intro: 'How the port gets its IPv6 addresses.',
  choices: [
    {
      value: 'auto',
      name: 'Automatic',
      summary: 'From the router\'s announcements (SLAAC), with DHCPv6 when the router asks for it.',
      pros: ['The usual way: works on any network with IPv6, and nothing breaks without it'],
      cons: ['Addresses can change with the prefix your provider hands out'],
      best: 'Almost always.',
    },
    {
      value: 'static',
      name: 'Fixed',
      summary: 'The addresses and gateway are set here; router announcements are ignored.',
      pros: ['An address that never moves'],
      cons: ['Breaks when the provider changes the prefix'],
    },
    {
      value: 'off',
      name: 'Off',
      summary: 'No IPv6 on this port at all, not even a link-local address.',
      pros: ['One protocol less to think about, for networks without IPv6'],
      cons: ['Some devices and services find each other over link-local IPv6'],
    },
  ],
}

export const BOND_MODES: Topic = {
  title: 'Bond modes',
  intro: 'How the ports of the bond share the work. All of them carry on when a cable or a switch port fails.',
  choices: [
    {
      value: 'active-backup',
      name: 'One at a time (active-backup)',
      summary: 'One port carries all traffic; when its link fails, the next takes over within a moment.',
      pros: ['Works with any switch, even with each cable in another switch', 'Nothing to set up on the switch'],
      cons: ['Never faster than one port'],
      best: 'Most homes: a second cable as a spare.',
    },
    {
      value: '802.3ad',
      name: 'Link aggregation (LACP, 802.3ad)',
      summary: 'The ports and the switch make one link together; the switch spreads traffic over them too.',
      pros: ['Several clients together get more than one port\'s speed, both ways', 'The standard way, which managed switches understand'],
      cons: [
        'Needs a managed switch with LACP on the ports the cables go into; without it the bond does not work properly',
        'One copy to one client still gets one port\'s speed',
      ],
      best: 'A managed switch with LACP.',
    },
    {
      value: 'balance-alb',
      name: 'Spread without the switch (balance-alb)',
      summary: 'The NAS spreads traffic over the ports by itself: outgoing per client, incoming by answering clients from different ports.',
      pros: ['More than one port\'s speed for several clients, with any switch'],
      cons: ['Incoming traffic is spread for IPv4 only', 'Some switches and routers get confused by the changing answers', 'One copy to one client still gets one port\'s speed'],
      best: 'Several clients and a switch without LACP.',
    },
  ],
}

export const WG_ROUTES: Topic = {
  title: 'What goes through the tunnel',
  intro: 'The tunnel takes the traffic to the networks named here (AllowedIPs); the rest goes out as before.',
  choices: [
    {
      value: 'some',
      name: 'Only some networks',
      summary: 'Only traffic to the networks you name goes through the tunnel, such as the home network at the other end.',
      pros: ['The NAS reaches the internet as before, also when the other end is down', 'Nothing changes for the clients that use the NAS'],
      cons: ['Name every network you want to reach'],
      best: 'Reaching another site: an office, a second home, a backup machine.',
    },
    {
      value: 'all',
      name: 'All traffic',
      summary: 'Everything the NAS sends to the internet goes through the tunnel (0.0.0.0/0 and ::/0); the local network stays direct.',
      pros: ['The NAS shows up on the internet with the address of the other end', 'The way of a VPN provider'],
      cons: [
        'When the other end is down, the NAS reaches no internet: no updates, no app images',
        'Reaching the NAS from the internet through a port of your router no longer works',
      ],
      best: 'A VPN provider, or sending the NAS out through another site.',
    },
  ],
}

export const VPN_REACH: Topic = {
  title: 'What devices reach',
  intro: 'The NAS enforces this, whatever a device has in its own settings. The rest of what a phone or laptop does on the internet never goes through the NAS.',
  choices: [
    {
      value: 'lan',
      name: 'The home network',
      summary: 'Devices reach the NAS and everything else in the networks you name, as if they were at home.',
      pros: ['Printers, cameras, Home Assistant: whatever is at home works outside too', 'Names keep working when the DNS server at home is used'],
      cons: ['A lost phone or laptop opens the whole home network until you remove it here'],
      best: 'Your own devices.',
    },
    {
      value: 'nas',
      name: 'Only this NAS',
      summary: 'Devices reach the NAS: its shares, its apps and this page. Nothing else at home.',
      pros: ['A lost device opens the NAS at most, and there it still needs a password'],
      cons: ['Other machines at home stay out of reach'],
      best: 'When the NAS is all you need outside, or when others use the VPN too.',
    },
  ],
}

export const POWER_BUTTON: Topic = {
  title: 'The power button',
  intro: 'What a short press on the power button of the NAS does. systemd-logind handles the press; byonas only tells it what to do.',
  choices: [
    {
      value: 'poweroff',
      name: 'Shut down',
      summary: 'A short press shuts the NAS down cleanly: apps and shares stop, everything is written to disk, then the power goes off.',
      pros: ['The way to turn a NAS off without a screen, a keyboard or this page'],
      cons: ['A child or a bumped knee turns the NAS off as well'],
      best: 'Most NAS owners: it is what the button is for, and Debian does it unless told otherwise.',
    },
    {
      value: 'reboot',
      name: 'Restart',
      summary: 'A short press restarts the NAS cleanly.',
      pros: ['A way back when the NAS cannot be reached over the network'],
      cons: ['No button is left to turn it off cleanly: from then on that is done from this page or over SSH'],
    },
    {
      value: 'ignore',
      name: 'Nothing',
      summary: 'A short press does nothing.',
      pros: ['Nobody turns the NAS off by accident'],
      cons: ['Holding the button for about 4 seconds still works, and cuts the power like pulling the plug, without shutting down'],
    },
  ],
  note: 'Holding the button for about 4 seconds is up to the motherboard, not Debian: it cuts the power whatever is set here.',
}
