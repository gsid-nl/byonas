// Types and calls for byonas-web's /api. The shapes mirror the Go structs in
// internal/overview, internal/system, internal/zfs, internal/mdraid
// and internal/mounts.

export interface SystemInfo {
  hostname: string
  // fqdn: the full name, when the machine has one
  fqdn?: string
  kernel: string
  debian: string
  uptime_seconds: number
}

export interface Scan {
  function: 'SCRUB' | 'RESILVER' | string
  state: 'SCANNING' | 'FINISHED' | 'CANCELED' | string
  start: number
  end: number
  examined: number
  to_examine: number
  errors: number
  paused: boolean
  // What zpool's "% done" counts, since pass_start (unix seconds).
  issued: number
  pass_start: number
}

export interface Vdev {
  name: string
  type: string
  state?: string
  read_errors: number
  write_errors: number
  checksum_errors: number
  path?: string
  // Names a disk for zpool also once it is gone.
  guid?: string
  // How large a disk that replaces this one must be at least, in bytes.
  replace_size?: number
  // What a top-level group or disk holds, in bytes.
  alloc?: number
  // ZFS is copying its data to the rest of the pool, after which it leaves.
  removing?: boolean
  children?: Vdev[]
}

// The last removal of a group or disk that copied data (zpool remove).
export interface Removal {
  state: string // SCANNING, FINISHED or CANCELED
  start: number
  end: number
  to_copy: number
  copied: number
}

export interface ZPool {
  name: string
  size: number
  alloc: number
  free: number
  health: string
  // Pool properties; expandsize is space on the disks the pool does not
  // use yet, after bigger disks took the place of smaller ones.
  autotrim: boolean
  autoexpand: boolean
  autoreplace: boolean
  expandsize: number
  errors: number
  scan?: Scan
  removal?: Removal
  vdevs: Vdev[]
  // What the pool is made of and how many disks may fail, in words.
  layout: string
  message?: string
  action?: string
}

export interface Pool extends ZPool {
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
  apps?: { total: number; running: number }
  hardware?: Hardware
}

export interface Hardware {
  cpu: {
    model: string
    cores: number
    threads: number
    usage?: number // percent busy over the last seconds
    load: [number, number, number]
    mhz?: number
    max_mhz?: number
    temp?: number // °C
    high?: number // where it gets too hot
    sensor?: string
  }
  memory: Memory
  gpus: Gpu[]
  disks?: DiskActivity // from the second sample on
  board?: Board
}

// What the disks did over the last few seconds.
export interface DiskActivity {
  disks: DiskLoad[]
  waiting?: number // percent of the time that programs waited for a disk
}

export interface DiskLoad {
  name: string // sda
  busy: number // percent of the time with work to do
  read: number // bytes a second
  write: number
  wait?: number // ms a request took on average, queue included
}

// The machine itself, from the firmware's DMI table.
export interface Board {
  vendor?: string
  name?: string
  product?: string // the system's name, when it is not the board's
  bios?: string
  asset_tag?: string
  slots?: number
  max_memory?: number // bytes
  modules: MemoryModule[]
}

export interface MemoryModule {
  slot: string
  size: number
  type?: string
  form?: string
  speed?: number // MT/s it runs at
  max_speed?: number
  manufacturer?: string
  part?: string
  rank?: number
}

// Memory split into parts that add up to total: apps (programs and the
// kernel), the ZFS cache, the files cache and free.
export interface Memory {
  total: number
  available: number
  apps: number
  zfs: number
  cache: number
  free: number
  zfs_max?: number
  zfs_hits?: number // percent of reads answered from memory, since boot
  swap_total: number
  swap_used: number
}

export interface Gpu {
  name: string
  vendor: string
  driver: string
  slot: string
  render?: string // /dev/dri/renderD128, what apps use it through
  virtual?: boolean
  usage?: number
  mem_used?: number
  mem_total?: number
  temp?: number
  power?: number // watts
  mhz?: number
  max_mhz?: number
}

// One graphics chip and what it still needs to convert video in hardware
// (gpu.status).
export interface GpuChip extends Gpu {
  kind?: 'intel' | 'amd' | 'nvidia'
  // setup: packages are missing; reboot: they are in, the driver or firmware
  // comes with a restart; other: a maker byonas has nothing for.
  state: 'ok' | 'setup' | 'reboot' | 'virtual' | 'other'
  bundle?: string // what packages.install calls its packages: gpu-intel
  missing?: string[]
  drivers?: string[] // the kernel drivers that suit it, the first the best
  firmware?: string[] // files the kernel could not load this boot
  decode?: string[]
  encode?: string[]
  video?: string // the VA-API driver, or NVIDIA's driver version
  video_error?: string
  gid?: number // the group that may use render, for group_add
  uuid?: string // how Docker tells NVIDIA cards apart
}

export interface GpuStatus {
  chips: GpuChip[]
  secure_boot: boolean
  key_enrolled?: boolean // DKMS's signing key is in the firmware
  toolkit: boolean // NVIDIA's container toolkit
}

export const getGpu = () => request<GpuStatus>('GET', '/api/gpu')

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
  if (res.status === 401 && path !== '/api/login' && path !== '/api/passkeys/login/finish') throw new Unauthorized(data?.error ?? 'Not logged in.')
  if (!res.ok) throw new ApiError(data?.error ?? `byonas-web answered ${res.status}.`)
  return data as T
}

export interface Session {
  user: string
  name?: string // the full name, when the account has one
  read_only?: boolean // byonasd changes nothing: every change is refused
}

export interface Profile {
  user: string
  name?: string
  home?: string
  groups: string[]
}

export const getSession = () => request<Session>('GET', '/api/session')
export const login = (user: string, password: string) => request<Session>('POST', '/api/login', { user, password })
export const logout = () => request<void>('POST', '/api/logout')
export const getProfile = () => request<Profile>('GET', '/api/profile')
export const setProfileName = (full_name: string) => request<void>('PUT', '/api/profile/name', { full_name })
export const setLoginPassword = (current: string, password: string) => request<void>('PUT', '/api/profile/password', { current, password })
export const getOverview = (signal?: AbortSignal) => request<Overview>('GET', '/api/overview', undefined, signal)

// The last hour (one point per 5 s) or day (per minute), kept by byonasd
// since it started; null where a value was not known.
export interface HardwareHistory {
  step: number
  times: number[]
  cpu: (number | null)[]
  temp?: (number | null)[]
  apps: number[]
  zfs: number[]
  cache: number[]
  total: number
  gpus: { name: string; slot: string; busy: (number | null)[] }[]
  // The busiest disk and programs waiting in percent, all disks together in
  // bytes a second.
  disks?: { busiest: (number | null)[]; waiting?: (number | null)[]; read: (number | null)[]; write: (number | null)[] }
}

export const getHardwareHistory = (range: 'hour' | 'day', signal?: AbortSignal) =>
  request<HardwareHistory>('GET', `/api/hardware/history?range=${range}`, undefined, signal)

export interface PasskeyInfo {
  id: string
  name: string
  created: string
  last_used?: string
}

interface Begin {
  ceremony: string
  options: unknown
}

export const passkeysAvailable = () => request<{ available: boolean }>('GET', '/api/passkeys/available')
export const passkeyLoginBegin = () => request<Begin>('POST', '/api/passkeys/login/begin', {})
export const passkeyLoginFinish = (ceremony: string, credential: unknown) =>
  request<Session>('POST', '/api/passkeys/login/finish', { ceremony, credential })
export const listPasskeys = () => request<PasskeyInfo[]>('GET', '/api/passkeys')
export const passkeyRegisterBegin = () => request<Begin>('POST', '/api/passkeys/register/begin', {})
export const passkeyRegisterFinish = (ceremony: string, name: string, credential: unknown) =>
  request<PasskeyInfo>('POST', '/api/passkeys/register/finish', { ceremony, name, credential })
export const deletePasskey = (id: string) => request<void>('DELETE', `/api/passkeys/${encodeURIComponent(id)}`)

export const getPools = () => request<ZPool[]>('GET', '/api/pools')
export interface NewPool {
  name: string
  layout: string
  disks: string[]
  compression: string
  atime: string
  snapshots: string
}
export const createPool = (p: NewPool) => request<void>('POST', '/api/pools', p)
export const growPool = (pool: string, how: string, disks: string[], target = '') =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/grow`, { how, disks, target })
export const scrub = (pool: string, stop = false) =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/scrub`, { stop })
// How often a pool is scrubbed and trimmed: Debian's monthly cron job, a
// weekly or monthly timer, or not at all.
export type Every = 'off' | 'weekly' | 'monthly'
export interface Plan {
  every: Every
  when?: string // "on the second Sunday of the month, at 00:24"
  by?: string // the cron file or the timer unit
  next?: number // unix seconds
  note?: string // why it is off, when nobody chose that
}
export interface PoolSchedule {
  pool: string
  scrub: Plan
  trim: Plan
  ssd: boolean // TRIM matters: not every disk spins
}
export const getPoolSchedules = () => request<PoolSchedule[]>('GET', '/api/pools/schedules')
export const setPoolSchedule = (pool: string, kind: 'scrub' | 'trim', every: Every) =>
  request<void>('PUT', `/api/pools/${encodeURIComponent(pool)}/schedule`, { kind, every })
export type PoolSetting = 'autotrim' | 'autoexpand' | 'autoreplace'
export const setPoolSetting = (pool: string, setting: PoolSetting, on: boolean) =>
  request<void>('PATCH', `/api/pools/${encodeURIComponent(pool)}/settings`, { [setting]: on })
// expandPool lets a pool use all the space of its disks (zpool online -e).
export const expandPool = (pool: string) => request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/expand`, {})
// removeFromPool takes a disk or group out of a pool: out of a mirror
// (detach), a cache, log or spare at once, or a data group after ZFS moved
// its data elsewhere. stopRemoval stops that moving.
export const removeFromPool = (pool: string, guid: string) =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/remove`, { guid })
export const stopRemoval = (pool: string) => request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/remove`, { stop: true })
export const replaceDisk = (pool: string, old: string, disk: string, confirm: string) =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/replace`, { old, disk, confirm })
// offlineDisk is the first step of replacing a disk: zpool offline (a cache
// or spare: zpool remove). onlineDisk undoes it.
export const offlineDisk = (pool: string, disk: string) =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/offline`, { disk })
export const onlineDisk = (pool: string, disk: string) =>
  request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/online`, { disk })
// clearPool is zpool clear: forget the errors, and go on after SUSPENDED.
export const clearPool = (pool: string) => request<void>('POST', `/api/pools/${encodeURIComponent(pool)}/clear`, {})

export interface Prop {
  value: string
  source: string
  from?: string
}

export interface Dataset {
  name: string
  type: 'filesystem' | 'volume'
  pool: string
  used: number
  available: number
  referenced: number
  quota: number
  mountpoint?: string
  mounted: boolean
  compression: Prop
  atime: Prop
  // The automatic snapshot schedule, e.g. "hourly=24,daily=14"; "-" when
  // not set anywhere, "off" when switched off.
  schedule: Prop
}

export interface Snapshot {
  name: string
  dataset: string
  snapshot: string
  used: number
  referenced: number
  created: number
}

// DatasetProps: a property left out stays as it is; '' inherits it again.
export interface DatasetProps {
  quota?: string
  compression?: string
  atime?: string
  snapshots?: string
}

const path = (name: string) => name.split('/').map(encodeURIComponent).join('/')

export const getDatasets = () => request<Dataset[]>('GET', '/api/datasets')
export const createDataset = (name: string, props: DatasetProps) =>
  request<void>('POST', '/api/datasets', { name, ...props })
export const setDataset = (name: string, props: DatasetProps) =>
  request<void>('PATCH', `/api/datasets/${path(name)}`, props)
export const destroyDataset = (name: string, recursive: boolean) =>
  request<void>('DELETE', `/api/datasets/${path(name)}`, { recursive })
export const getSnapshots = () => request<Snapshot[]>('GET', '/api/snapshots')
export const takeSnapshot = (dataset: string, name: string, recursive: boolean) =>
  request<void>('POST', '/api/snapshots', { dataset, name, recursive })
export const destroySnapshot = (name: string) => request<void>('DELETE', `/api/snapshots/${path(name)}`, {})

// Disks, as byonasd reads them from lsblk and smartctl.
export interface DiskUse {
  kind: 'pool' | 'array' | 'mount' | 'swap' | 'filesystem' | 'mapper'
  name: string
  role?: string
  imported?: boolean
  device: string
  // The vdev in an imported pool this device is: what pools.replace takes.
  guid?: string
}

export interface SelfTest {
  type: string
  passed: boolean
  status: string
  hours: number
}

export interface Smart {
  available: boolean
  error?: string
  standby?: boolean
  passed: boolean
  temperature?: number
  power_on_hours?: number
  problems: string[]
  last_test?: SelfTest
  testing?: number
  can_test: boolean
  short_minutes?: number
  long_minutes?: number
  read: number
  details?: SmartDetails
}

// Counters are absent when the disk does not keep them.
export interface SmartDetails {
  brand?: string
  family?: string // product line, such as Western Digital Red Plus
  model?: string
  form_factor?: string
  firmware?: string
  ssd?: boolean
  rpm?: number
  interface?: string
  logical_sector?: number
  physical_sector?: number
  power_cycles?: number
  start_stops?: number
  load_cycles?: number
  reallocated?: number
  pending?: number
  uncorrectable?: number
  crc_errors?: number
  error_log?: number
  written?: number
  read_bytes?: number
  percent_used?: number
  available_spare?: number
  spare_threshold?: number
  unsafe_shutdowns?: number
  media_errors?: number
  attributes?: SmartAttribute[]
}

export interface SmartAttribute {
  id: number
  name: string
  value: number
  worst: number
  thresh: number
  raw: string
  failed?: string // now, past
  prefailure?: boolean
}

export interface Disk {
  name: string
  path: string
  id?: string
  model?: string
  serial?: string
  size: number
  transport?: string
  rotational: boolean
  partitions?: number
  used_by: DiskUse[]
  erasable?: boolean
  smart?: Smart
}

// What byonas saw of a disk of a pool, by vdev guid: which disk it was,
// also once it is taken out. out: a cache or spare disk taken out of its
// pool, for a new one to take its place.
export interface Known {
  name: string
  model?: string
  serial?: string
  size: number
  pool: string
  role?: string
  out?: boolean
}
export const getDisksSeen = () => request<Record<string, Known>>('GET', '/api/disks/seen')

export const getDiskActivity = () => request<DiskActivity>('GET', '/api/disks/activity')
export const getDisks = () => request<Disk[]>('GET', '/api/disks')
export const startSelfTest = (disk: string, test: 'short' | 'long') =>
  request<void>('POST', `/api/disks/${encodeURIComponent(disk)}/test`, { test })

// Apps: Docker Compose stacks in /opt/stacks.
export type UpdateState = 'available' | 'current' | 'restart' | 'unchecked' | 'local' | 'pinned' | 'error'

export interface Container {
  name: string
  service: string
  image: string
  version?: string
  state: string
  status: string
  started?: number // unix seconds: when it last started
  finished?: number // and when it last stopped
  health?: string
  ports: string[]
  endpoints: string[]
  memory?: number
  memory_limit?: number
  cpu?: number
  update: UpdateState
  update_error?: string
  checked?: number
}

export interface Job {
  action: string
  started: number
  ended?: number
  ok: boolean
  output: string
}

export interface Stack {
  name: string
  dir: string
  file?: string
  managed: boolean
  state: 'running' | 'partial' | 'stopped' | 'down'
  containers: Container[]
  problems: string[]
  access?: { service: string; what: string; full: boolean }[]
  graphics?: { service: string; device: string }[] // the graphics chips its services have
  job?: Job
}

export type StackAction = 'up' | 'stop' | 'restart' | 'down' | 'update'

export const getStacks = () => request<Stack[]>('GET', '/api/stacks')
export const checkUpdates = () => request<void>('POST', '/api/stacks/check', {})
export const stackAction = (stack: string, action: StackAction) =>
  request<void>('POST', `/api/stacks/${encodeURIComponent(stack)}/action`, { action })
export const getStackLogs = (stack: string, lines: number) =>
  request<{ output: string }>('GET', `/api/stacks/${encodeURIComponent(stack)}/logs?lines=${lines}`)
export const getCompose = (stack: string) =>
  request<{ file: string; content: string }>('GET', `/api/stacks/${encodeURIComponent(stack)}/compose`)
export const saveCompose = (stack: string, content: string) =>
  request<void>('PUT', `/api/stacks/${encodeURIComponent(stack)}/compose`, { content })
export const createStack = (stack: string, content: string) => request<void>('POST', '/api/stacks', { stack, content })

export interface NfsClient {
  host: string
  access: 'rw' | 'ro'
  writes: 'sync' | 'async'
  squash: 'root_squash' | 'no_root_squash' | 'all_squash'
  other: string[]
}

export interface NfsExport {
  path: string
  clients: NfsClient[]
  file: string
  line: number
  editable: boolean
  why?: string
  active: boolean
  missing?: boolean
}

export interface SharesStatus {
  installed: boolean
  running: boolean
  exports: NfsExport[]
}

const sharePath = (path: string) => path.split('/').map(encodeURIComponent).join('/')
export const getShares = () => request<SharesStatus>('GET', '/api/shares')
export const setShare = (path: string, clients: NfsClient[]) =>
  request<void>('PUT', `/api/shares${sharePath(path)}`, { clients })
export const deleteShare = (path: string) => request<void>('DELETE', `/api/shares${sharePath(path)}`, {})

export interface SmbShare {
  name: string
  path: string
  comment: string
  users: string[] // accounts and @groups; empty: every account with a Samba password
  read_only: boolean
  browseable: boolean
  group: string // new files belong to this group, which may change them
  time_machine: boolean
  time_machine_max: string // such as 500G; empty: no cap
  spotlight: boolean // Finder's search field searches it through byonasd's index
  editable: boolean
  why?: string
  line: number
  missing?: boolean
  special?: boolean
}

export interface SmbGroup {
  name: string
  members: string[]
  primary?: string[] // members for whom it is their own group: they stay in it
}

export interface SmbUser {
  name: string
  full_name?: string
  samba: boolean
  disabled?: boolean
  share_only?: boolean // cannot log in on the NAS: an account for the shares, byonas may remove it
}

// The index behind Spotlight search.
export interface SmbSearch {
  on: boolean // a share has it on
  indexing?: boolean
  files: number
  updated?: string
  quiet?: string[] // mount points that send no news of changes
  error?: string
}

export interface SmbStatus {
  installed: boolean
  running: boolean
  fruit: boolean // the vfs module Time Machine needs (samba-vfs-modules)
  can_search: boolean // this Samba can search for Macs
  search: SmbSearch
  shares: SmbShare[]
  users: SmbUser[]
  groups: SmbGroup[]
}

export interface SmbShareInput {
  new: boolean
  path: string
  comment: string
  users: string[]
  read_only: boolean
  browseable: boolean
  group: string
  time_machine: boolean
  time_machine_max: string
  spotlight: boolean
}

export const getSmb = () => request<SmbStatus>('GET', '/api/smb')
export const setSmbShare = (name: string, share: SmbShareInput) =>
  request<void>('PUT', `/api/smb/shares/${encodeURIComponent(name)}`, share)
export const deleteSmbShare = (name: string) => request<void>('DELETE', `/api/smb/shares/${encodeURIComponent(name)}`, {})
export const setSmbPassword = (user: string, password: string) =>
  request<void>('PUT', `/api/smb/users/${encodeURIComponent(user)}/password`, { password })
export const deleteSmbUser = (user: string) => request<void>('DELETE', `/api/smb/users/${encodeURIComponent(user)}`, {})
export const addSmbAccount = (a: { name: string; full_name: string; password: string; groups: string[] }) =>
  request<void>('POST', '/api/smb/accounts', a)
export const deleteSmbAccount = (user: string) => request<void>('DELETE', `/api/smb/accounts/${encodeURIComponent(user)}`, {})
export const addSmbGroup = (name: string, members: string[]) => request<void>('POST', '/api/smb/groups', { name, members })
export const setSmbGroupMembers = (name: string, members: string[]) =>
  request<void>('PUT', `/api/smb/groups/${encodeURIComponent(name)}/members`, { members })
export const deleteSmbGroup = (name: string) => request<void>('DELETE', `/api/smb/groups/${encodeURIComponent(name)}`, {})

export interface MailSetup {
  installed: boolean
  sendmail: string // "msmtp", "" or the other program /usr/sbin/sendmail is
  mail_command: boolean
  file: string
  account: string
  aliases: string
  host: string
  port: number
  security: 'tls' | 'starttls' | 'off'
  user: string
  password_set: boolean
  from: string
  to: string
}

export interface AlertSender {
  id: 'zed' | 'scrub' | 'smartd' | 'mdadm' | 'byonas'
  ok: boolean
  text: string
  fix?: string
  action?: 'smartd-mail' | 'smartd-nvme' // what byonas fixes itself, with a button
  note?: string // something wrong with what it mails, while it does mail
}

export interface AlertsStatus {
  mail: MailSetup
  senders: AlertSender[]
  scrubs_always: boolean
  // open: the alerts byonas itself watches and mails
  open: WatchedAlert[]
}

export interface WatchedAlert {
  key: string
  subject: string
  since: number
  after: number // seconds open before it is mailed
  mailed: boolean
  solved?: boolean // closed, the mail that says so not sent yet
}

export interface MailSettings {
  host: string
  port: number
  security: string
  user: string
  password: string // "" keeps the one there is
  from: string
  to: string
}

export const getAlerts = () => request<AlertsStatus>('GET', '/api/alerts')
export const setMail = (m: MailSettings) => request<void>('PUT', '/api/alerts/mail', m)
export const setScrubMail = (always: boolean) => request<void>('PUT', '/api/alerts/scrubs', { always })
export const testMail = () => request<void>('POST', '/api/alerts/test', {})
export const smartdMail = () => request<void>('POST', '/api/alerts/smartd', {})
export const smartdNVMe = () => request<void>('POST', '/api/alerts/smartd/nvme', {})

// What a short press on the power button does, as systemd-logind says;
// set is what byonas's drop-in sets.
export interface PowerStatus {
  action: string
  set?: string
}

export const getPower = () => request<PowerStatus>('GET', '/api/power')
export const setPower = (action: string) => request<void>('PUT', '/api/power', { action })

export interface ServiceUnit {
  unit: string
  description: string
  role?: string
  active: string
  sub: string
  enabled: string
  since?: number
  result?: string
  actions: ('start' | 'restart' | 'stop')[]
}

export const getServices = () => request<ServiceUnit[]>('GET', '/api/services')
export const serviceAction = (unit: string, action: string) =>
  request<void>('POST', `/api/services/${encodeURIComponent(unit)}/action`, { action })
export const getServiceLogs = (unit: string, lines = 100) =>
  request<{ text: string }>('GET', `/api/services/${encodeURIComponent(unit)}/logs?lines=${lines}`)

export interface AptPackage {
  name: string
  from?: string
  to: string
  origin: string
  security: boolean
}

export interface AptJob {
  what: string // refresh, security, all, install:<name> or byonas:<version>
  started: number
  running: boolean
  ok: boolean
  output: string
}

export interface UpdatesStatus {
  checked: number
  packages: AptPackage[]
  removals: string[]
  reboot: { needed: boolean; why?: string; running: string; newest: string; zfs_ready: boolean }
  auto: { installed: boolean; enabled: boolean }
  job?: AptJob
}

export const getUpdates = () => request<UpdatesStatus>('GET', '/api/updates')
export const refreshUpdates = () => request<void>('POST', '/api/updates/refresh', {})
export const installUpdates = (what: string) => request<void>('POST', '/api/updates/install', { what })
export const setAutoUpdates = (enabled: boolean) => request<void>('PUT', '/api/updates/auto', { enabled })
// byonas itself: the version that runs, and a newer signed release.
export interface ByonasStatus {
  version: string
  newest?: string
  notes?: string // the page that says what is new
  checked?: number
  error?: string // why the last look failed
  auto: boolean
}

export const getByonas = () => request<ByonasStatus>('GET', '/api/byonas')
export const checkByonas = () => request<void>('POST', '/api/byonas/check', {})
export const setByonasAuto = (enabled: boolean) => request<void>('PUT', '/api/byonas/auto', { enabled })
export const updateByonas = (version: string) => request<void>('POST', '/api/byonas/update', { version })
export const rebootNow = () => request<void>('POST', '/api/system/reboot', {})

export interface NetAddress {
  family: 'inet' | 'inet6'
  address: string
  prefix: number
  scope: string
  dynamic: boolean
}

export interface NetInterface {
  name: string
  kind: string
  state: string
  mac?: string
  mtu: number
  speed?: number
  master?: string
  docker?: boolean
  rx: number
  tx: number
  addresses: NetAddress[]
}

export interface NetworkStatus {
  interfaces: NetInterface[]
  gateways: { family: string; address: string; interface: string; metric: number }[]
  dns: string[]
}

export const getNetwork = () => request<NetworkStatus>('GET', '/api/network')

export interface NetFamily {
  mode: string // dhcp, static, off; IPv6: auto, static, off
  addresses: string[] // with prefix length
  gateway?: string
}

export interface NetConfig {
  interface: string
  mac?: string
  stack: string // networkd, netplan, ifupdown, networkmanager, '' (nothing)
  file?: string
  editable: boolean
  why?: string
  kept?: string[] // settings of its file byonas keeps as they are: "[DHCPv4] UseDNS=no"
  new_file?: string
  writer?: string // what byonas writes the change for: networkd, netplan or ifupdown
  ipv4: NetFamily
  ipv6: NetFamily
  dns: string[]
  mtu?: number
  kind?: 'bond' // a bond; an ethernet port when absent
  bond?: { mode: string; ports: string[] }
  master?: string // the bond this port is part of
  connection?: string // NetworkManager's connection, for a port it sets up
  also?: NetConfig[] // other programs that set the same port up as well
  routes?: NetRoute[] // its default routes and what set each
}

export interface NetRoute {
  family: 'inet' | 'inet6'
  gateway: string
  metric: number
  by: string // networkd, networkmanager, ifupdown, ra, '' (not known)
}

export interface NetPending {
  interface: string
  deadline: number // unix seconds
  failed?: string // the end of what loading the change printed, when it failed
}

export interface NetconfStatus {
  configs: NetConfig[]
  pending?: NetPending
}

export interface NetChange {
  ipv4: NetFamily
  ipv6: NetFamily
  dns: string[]
  mtu: number
}

export const getNetconf = () => request<NetconfStatus>('GET', '/api/network/config')
export interface NetTry {
  token: string // keeps the change
  deadline: number // unix seconds
}

export const setNetconf = (iface: string, c: NetChange) =>
  request<NetTry>('PUT', `/api/network/config/${encodeURIComponent(iface)}`, c)
export const setBond = (name: string, b: { mode: string; ports: string[]; ipv4: NetFamily; ipv6: NetFamily; dns: string[]; mtu: number }) =>
  request<NetTry>('PUT', `/api/network/bonds/${encodeURIComponent(name)}`, b)
export const releaseNetwork = (iface: string) => request<NetTry>('POST', `/api/network/config/${encodeURIComponent(iface)}/release`, {})
export const unbondNetwork = (name: string) => request<NetTry>('DELETE', `/api/network/bonds/${encodeURIComponent(name)}`, {})
export const confirmNetwork = (token: string) => request<void>('POST', '/api/network/confirm', { token })
export const undoNetwork = () => request<void>('POST', '/api/network/undo', {})

// The HTTPS certificate byonasd gets from Let's Encrypt (DNS-01); the API
// password stays on the NAS.
export interface CertStatus {
  host: string
  email?: string
  provider: string
  staging: boolean
  auth_id?: string
  sub_auth_id?: string
  has_password: boolean
  cert?: { names: string[]; issuer: string; not_before: number; not_after: number }
  last?: { at: number; ok: boolean; message: string; log: string[] }
  running: boolean
  next?: number
  resolves: string[]
  here: boolean
  dir: string
}

export interface CertInput {
  host: string
  email: string
  provider: string
  staging: boolean
  cloudns: { auth_id?: string; sub_auth_id?: string; password?: string }
}

export const getCerts = () => request<CertStatus>('GET', '/api/certs')
export const setCerts = (c: CertInput) => request<void>('PUT', '/api/certs', c)
export const renewCert = () => request<void>('POST', '/api/certs/renew', {})

// WireGuard tunnels as a client, in /etc/wireguard; the private key stays
// on the NAS.
export interface WgPeer {
  public_key: string
  endpoint: string
  allowed_ips: string[]
  keepalive?: number
  preshared: boolean
  full: boolean // all traffic, not some networks
}

export interface WgTunnel {
  name: string
  file?: string
  address: string[]
  dns: string[]
  mtu?: number
  public_key?: string // this machine's
  peer?: WgPeer
  peers: number
  editable: boolean
  why?: string
  active: boolean
  boot: boolean
  failed?: boolean
  handshake?: number // unix seconds
  rx: number
  tx: number
  pending?: { action: string; deadline: number }
}

export interface WgStatus {
  installed: boolean
  resolvconf: boolean
  tunnels: WgTunnel[]
}

export interface WgInput {
  address: string[]
  dns: string[]
  mtu: number
  private_key?: string // empty keeps it, or makes one for a new tunnel
  peer: { public_key: string; endpoint: string; allowed_ips: string[]; keepalive: number; preshared_key?: string }
}

const wg = (name: string, rest = '') => `/api/wireguard/${encodeURIComponent(name)}${rest}`
export const getWireguard = () => request<WgStatus>('GET', '/api/wireguard')
export const setWireguard = (name: string, t: WgInput) => request<void>('PUT', wg(name), t)
export const importWireguard = (name: string, conf: string) => request<void>('PUT', wg(name, '/file'), { conf })
export const turnWireguard = (name: string, on: boolean) => request<void>('PUT', wg(name, '/up'), { on })
export const bootWireguard = (name: string, on: boolean) => request<void>('PUT', wg(name, '/boot'), { on })
export const keepWireguard = (name: string) => request<void>('POST', wg(name, '/keep'), {})
export const deleteWireguard = (name: string) => request<void>('DELETE', wg(name), {})

// The NAS as a WireGuard server: phones and laptops connect to it from
// outside. A device's file holds its private key and is given once.
export interface VpnDevice {
  name: string
  address: string
  added: number // unix seconds
  handshake?: number // unix seconds
  rx: number
  tx: number
  agent?: string // the machine whose byonas agent keeps this device
  waiting?: boolean // that agent did not send its key yet
}

// A machine with the byonas agent, which connects it without a code or file.
export interface VpnAgent {
  os: string
  seen?: string
  able: boolean
  outdated?: boolean // not able, but byonas has a newer agent, which it fetches by itself
  state?: { off?: boolean; on?: string; home?: boolean; error?: string }
}

export interface VpnServer {
  installed: boolean
  set_up: boolean // before that, the rest is a proposal
  active: boolean
  failed?: boolean
  endpoint: string
  port: number
  address?: string // the NAS in the VPN
  reach: 'nas' | 'lan'
  lan: string[]
  dns: string[]
  inside?: string // the endpoint points to this address inside the house, when asked at home
  local?: string // the NAS at home: where the router sends the port
  devices: VpnDevice[]
  agents: Record<string, VpnAgent>
  name: VpnName
}

// VpnName is the name byonas keeps on the house's address (dynamic DNS).
export interface VpnName {
  provider?: string // the DNS provider byonas has a login for
  host?: string // absent: off
  address?: string
  changed?: number
  checked?: number
  error?: string
  since?: number
  ipv6?: string[]
}

export type VpnServerInput = Pick<VpnServer, 'endpoint' | 'port' | 'reach' | 'lan' | 'dns'>

export const getVpnServer = () => request<VpnServer>('GET', '/api/vpn')
export const setVpnServer = (v: VpnServerInput) => request<void>('PUT', '/api/vpn', v)
// An empty host stops it. With elsewhere in the answer nothing was changed: the
// name leads there now, so ask, and send it again with replace.
export const setVpnName = (host: string, replace = false) => request<{ elsewhere?: string; address?: string }>('PUT', '/api/vpn/name', { host, replace })
export const turnVpnServer = (on: boolean) => request<void>('PUT', '/api/vpn/up', { on })
export const addVpnDevice = (name: string, renew = false) => request<{ name: string; conf: string }>('POST', '/api/vpn/devices', { name, renew })
export const allowVpnAgent = (machine: string) => request<void>('PUT', `/api/vpn/agents/${encodeURIComponent(machine)}`, {})
export const removeVpnDevice = (name: string) => request<void>('DELETE', `/api/vpn/devices/${encodeURIComponent(name)}`, {})

export const eraseDisk = (disk: string, confirm: string) =>
  request<void>('POST', `/api/disks/${encodeURIComponent(disk)}/erase`, { confirm })

// What the registry says about an image: what its tag points to now and
// the newer versions next to it.
export interface ImageVersions {
  repo: string
  tag: string
  digest: string
  current: string
  current_error?: string
  newer: string[]
  tags_error?: string
}

export const getImageVersions = (image: string) =>
  request<ImageVersions>('GET', `/api/images/versions?image=${encodeURIComponent(image)}`)

// What an image says about itself (from its registry, without pulling it)
// and what its documentation says: LinuxServer.io's metadata, or the README.
export interface DocPort {
  port: string
  udp: boolean
  host?: string
  desc?: string
  optional: boolean
}
export interface DocPath {
  path: string
  example?: string
  desc?: string
  optional: boolean
}
export interface DocEnv {
  name: string
  value?: string
  desc?: string
  optional: boolean
}
export interface DocExtra {
  key: string
  value: unknown
  desc?: string
  optional: boolean
}
export interface ImageInfo {
  image: string
  repo: string
  description: string
  docs: '' | 'linuxserver' | 'readme'
  links: { label: string; url: string }[]
  platforms: string[]
  arch: string
  runs: boolean
  user?: string
  ports: DocPort[]
  volumes: DocPath[]
  devices: DocPath[]
  env: DocEnv[]
  extra: DocExtra[]
  example?: string
  image_error?: string
  docs_error?: string
}

export const getImageInfo = (image: string) => request<ImageInfo>('GET', `/api/images/info?image=${encodeURIComponent(image)}`)

export interface SearchHit {
  image: string
  source: 'official' | 'linuxserver' | 'dockerhub' | 'name'
  description: string
  stars: number
  pulls: number
  category?: string
}
export interface ImageSearch {
  hits: SearchHit[]
  hub_error?: string
  lsio_error?: string
}

export const searchImages = (q: string) => request<ImageSearch>('GET', `/api/images/search?q=${encodeURIComponent(q)}`)

// A package byonas may install, by the name the page knows it by; apt runs
// in the background, packages.job follows it.
export const installPackage = (name: string) => request<void>('POST', '/api/packages/install', { name })
export const getPackageJob = () => request<AptJob | Record<string, never>>('GET', '/api/packages/job')

// OpenVPN connections as a client, in /etc/openvpn/client; the password
// stays on the NAS.
export interface OvpnClient {
  name: string
  file: string
  remotes: string[] // host port/proto
  full: boolean // the file sends all traffic through it
  auth: boolean // logs in with a username and password
  user?: string
  why?: string // why byonas does not start it
  active: boolean
  connecting: boolean
  problem?: string // the last error while connecting
  failed: boolean
  boot: boolean
  interface?: string
  addresses: string[]
  pending?: { action: string; deadline: number }
}

export interface OvpnStatus {
  installed: boolean
  clients: OvpnClient[]
}

const ovpn = (name: string, rest = '') => `/api/openvpn/${encodeURIComponent(name)}${rest}`
export const getOpenvpn = () => request<OvpnStatus>('GET', '/api/openvpn')
export const importOpenvpn = (name: string, conf: string, user: string, password: string) =>
  request<void>('PUT', ovpn(name, '/file'), { conf, user, password })
export const loginOpenvpn = (name: string, user: string, password: string) => request<void>('PUT', ovpn(name, '/login'), { user, password })
export const turnOpenvpn = (name: string, on: boolean) => request<void>('PUT', ovpn(name, '/up'), { on })
export const bootOpenvpn = (name: string, on: boolean) => request<void>('PUT', ovpn(name, '/boot'), { on })
export const keepOpenvpn = (name: string) => request<void>('POST', ovpn(name, '/keep'), {})
export const deleteOpenvpn = (name: string) => request<void>('DELETE', ovpn(name), {})
export const getOpenvpnLogs = (name: string) => request<{ output: string }>('GET', ovpn(name, '/logs'))

// Backups of other machines: restic's REST server on the NAS
// (internal/backup).
export interface BackupSnapshot {
  id: string
  time: string
  host: string
  paths: string[]
  summary?: { files_new: number; files_changed: number; data_added: number; files: number; bytes: number }
  duration?: number
}

export interface BackupMachine {
  name: string
  state: 'ok' | 'late' | 'overdue' | 'error'
  access: boolean
  snapshots: number
  last?: BackupSnapshot
  created: string
  size: number
  // What the data packs take: more than 0 once a backup sent something.
  sent: number
  error?: string
}

export interface AgentSettings {
  paths: string[]
  excludes: string[]
  every_hours: number
  limit_upload_kib: number
  over_vpn?: boolean // back up over the VPN too, not only at home
}

export interface AgentRun {
  start: string
  end: string
  ok: boolean
  error?: string
  snapshot?: string
  files_new: number
  files_changed: number
  data_added: number
  stopped?: boolean
}

export interface AgentProgress {
  percent: number
  files_done: number
  total_files: number
  bytes_done: number
  total_bytes: number
  seconds_elapsed: number
  seconds_remaining?: number
  error_count?: number
  current_files?: string[]
}

export interface AgentInfo {
  hostname: string
  os: string
  version: string
  paired: string
  seen?: string
  running?: string
  progress?: AgentProgress
  last?: AgentRun
  settings: AgentSettings
  run_now: boolean
  features: string[]
  stopping?: boolean
  // The restore that runs or ran last, and one the agent did not pick up yet.
  restore?: RestoreRun
  restore_pending?: RestoreRequest
  // How its synced folders go, as the agent says.
  syncs?: SyncState[]
  // byonas serves a newer agent than this one.
  outdated?: boolean
}

// A folder on a machine kept the same as a folder on the NAS by the agent.
export interface FolderSync {
  id: string
  machine: string
  local: string
  folder: string
  paused?: boolean
  // When a large delete was allowed.
  allow?: string
  // byonas sees changes in the NAS folder as they happen.
  watched?: boolean
}

export interface SyncState {
  id: string
  running?: string
  last?: string
  error?: string
  // The last round did not delete this many paths and waits for Allow.
  deletes?: number
  stopped?: string
  // Since the agent started.
  uploaded?: number
  downloaded?: number
  deleted_here?: number
  deleted_there?: number
  conflicts?: number
  changed?: string
  watching?: boolean
  // The last round's.
  skipped?: number
  problems?: string[]
}

// Putting a file or folder of a backup back on its machine, by the agent,
// in a new folder: target gets the last element of path.
export interface RestoreRequest {
  id: string
  snapshot: string
  path: string
  target: string
}

export interface RestoreRun extends RestoreRequest {
  start: string
  end?: string
  ok: boolean
  error?: string
  progress?: AgentProgress
  files: number
  bytes: number
}

// One folder of a backup, as byonasd reads it on the NAS.
export interface SnapshotListing {
  path: string
  entries: SnapshotEntry[]
  more?: boolean
}

export interface SnapshotEntry {
  name: string
  type: 'dir' | 'file' | 'symlink' | string
  path: string
  size: number
  mtime: string
}

// A folder on a machine and its subfolders, as its agent lists them.
export interface AgentFolder {
  path: string
  dirs: { name: string; path: string }[]
  error?: string
  more?: boolean
}

export interface PendingPairing {
  name: string
  code: string
  expires: string
}

export interface AgentDownload {
  os: string
  arch: string
  file: string
  size: number
  sha256: string
}

export interface Pairing extends PendingPairing {
  url: string
  fingerprint?: string
  downloads: AgentDownload[]
}

export interface BackupStatus {
  agents: Record<string, AgentInfo>
  pairings: PendingPairing[]
  // The version of the agents this byonas serves, and the builds.
  agent_version: string
  downloads: AgentDownload[]
  // Fetching them needs curl -k: the NAS has a self-signed certificate.
  self_signed?: boolean
  installed: boolean
  dir?: string
  byonas: boolean
  running: boolean
  port?: number
  tls?: 'letsencrypt' | 'self-signed'
  fingerprint?: string
  certificate?: string
  machines: BackupMachine[]
  retention: string
}

export interface BackupAdded {
  name: string
  user: string
  password: string
  repo_password: string
  path: string
  port: number
  fingerprint?: string
  certificate?: string
}

export const getBackup = () => request<BackupStatus>('GET', '/api/backup')
export const setupBackup = (dir: string) => request<void>('PUT', '/api/backup', { dir })
export const addBackupMachine = (name: string) => request<BackupAdded>('POST', '/api/backup/machines', { name })
export const createPairing = (name: string) => request<Pairing>('POST', '/api/backup/pairings', { name })
export const runBackupNow = (name: string) => request<void>('POST', `/api/backup/machines/${encodeURIComponent(name)}/run`, {})
export const stopBackup = (name: string) => request<void>('POST', `/api/backup/machines/${encodeURIComponent(name)}/stop`, {})
export const getFolderSyncs = () => request<FolderSync[]>('GET', '/api/foldersync')
export const addFolderSync = (s: { machine: string; local: string; folder: string }) => request<FolderSync>('POST', '/api/foldersync', s)
export const removeFolderSync = (id: string) => request<void>('DELETE', `/api/foldersync/${encodeURIComponent(id)}`, {})
export const pauseFolderSync = (id: string, paused: boolean) => request<void>('PUT', `/api/foldersync/${encodeURIComponent(id)}/paused`, { paused })
export const allowFolderSync = (id: string) => request<void>('POST', `/api/foldersync/${encodeURIComponent(id)}/allow`, {})
export const agentFolder = (name: string, path: string) =>
  request<AgentFolder>('POST', `/api/backup/machines/${encodeURIComponent(name)}/folders`, { path })
export const setBackupSettings = (name: string, s: AgentSettings) =>
  request<void>('PUT', `/api/backup/machines/${encodeURIComponent(name)}/settings`, s)
export const removeBackupMachine = (name: string, data: boolean) =>
  request<void>('DELETE', `/api/backup/machines/${encodeURIComponent(name)}`, { data })
export const getBackupSnapshots = (name: string) =>
  request<BackupSnapshot[]>('GET', `/api/backup/machines/${encodeURIComponent(name)}/snapshots`)
export const listSnapshot = (name: string, snapshot: string, path: string) =>
  request<SnapshotListing>(
    'GET',
    `/api/backup/machines/${encodeURIComponent(name)}/snapshots/${snapshot}/ls?path=${encodeURIComponent(path)}`,
  )
// The browser downloads this itself: a file as it is, a folder as a zip file.
export const snapshotDownloadURL = (name: string, snapshot: string, path: string, zip: boolean) =>
  `/api/backup/machines/${encodeURIComponent(name)}/snapshots/${snapshot}/download?path=${encodeURIComponent(path)}${zip ? '&zip=1' : ''}`
export const restoreToMachine = (name: string, r: { snapshot: string; path: string; target: string }) =>
  request<void>('POST', `/api/backup/machines/${encodeURIComponent(name)}/restore`, r)

// The off-site copy of the NAS itself: restic, from a ZFS snapshot of each
// chosen dataset, to an SFTP server or a cloud sync account.
export interface OffsiteTarget {
  kind: 'sftp' | 'account'
  host?: string
  port?: number
  user?: string
  path?: string
  account?: string
}
export interface OffsiteConfig extends OffsiteTarget {
  datasets: string[]
  at: string
  created: string
}
export interface OffsiteRun {
  start: string
  end: string
  ok: boolean
  error?: string
  stopped?: boolean
  snapshot?: string
  files_new: number
  files_changed: number
  data_added: number
  files: number
  bytes: number
  unreadable?: number
  pruned?: boolean
}
export interface OffsiteDataset {
  name: string
  mountpoint: string
  mounted: boolean
  used: number
}
export interface OffsiteStatus {
  installed: boolean
  ssh: boolean
  config?: OffsiteConfig
  repository?: string
  public_key?: string
  host_keys?: string[]
  accounts: string[]
  datasets: OffsiteDataset[]
  hostname: string
  running: boolean
  progress?: { phase: 'snapshot' | 'backup' | 'forget' | 'prune'; start: string; progress?: AgentProgress }
  last?: OffsiteRun
  last_ok?: OffsiteRun
  next?: number
  state?: 'ok' | 'late' | 'overdue'
  keep: string[]
}
export const getOffsite = () => request<OffsiteStatus>('GET', '/api/offsite')
export const makeOffsiteKey = () => request<{ public_key: string }>('POST', '/api/offsite/key', {})
export const setupOffsite = (a: OffsiteTarget & { password: string; datasets: string[]; at: string }) =>
  request<void>('POST', '/api/offsite', a)
export const updateOffsite = (a: { datasets: string[]; at: string }) => request<void>('PUT', '/api/offsite', a)
export const removeOffsite = () => request<void>('DELETE', '/api/offsite')
export const runOffsite = () => request<void>('POST', '/api/offsite/run', {})
export const stopOffsite = () => request<void>('POST', '/api/offsite/stop', {})
// The browser downloads this itself.
export const offsiteRecoveryURL = '/api/offsite/recovery'

// Cloud sync: folders on the NAS kept in step with Google Drive, Dropbox
// and OneDrive through rclone.
export interface CloudUsage {
  total?: number
  used?: number
  free?: number
  trashed?: number
}

export interface CloudAccount {
  name: string
  type: string
  provider: string
  own_app: boolean
  usage?: CloudUsage
  error?: string
  used_by: string[]
}

export type SyncDirection = 'up' | 'down' | 'both'

export interface SyncTask {
  name: string
  local: string
  account: string
  path: string
  direction: SyncDirection
  every_minutes: number
  limit_kib: number
}

export interface SyncProgress {
  step: number
  steps: number
  bytes: number
  total_bytes: number
  transfers: number
  total_transfers: number
  checks: number
  total_checks: number
  deletes: number
  errors: number
  speed: number
  eta?: number
  elapsed: number
  current?: string[]
}

export interface SyncTaskStatus extends SyncTask {
  unit: string
  manual: boolean
  description?: string
  commands?: string[][]
  schedule: string
  scheduled: boolean
  running: boolean
  started?: number
  ended?: number
  result?: 'success' | 'failed'
  next?: number
  progress?: SyncProgress
  last?: SyncProgress
  error?: string
}

export interface CloudSyncStatus {
  installed: boolean
  accounts: CloudAccount[]
  tasks: SyncTaskStatus[]
  providers: Record<string, string>
  every: number[]
  // rclone about runs in the background: ask again in a moment.
  usage_pending?: boolean
}

export interface CloudAccountArgs {
  name: string
  provider: string
  token: string
  client_id: string
  client_secret: string
}

export const getCloudSync = () => request<CloudSyncStatus>('GET', '/api/cloudsync')
export const addCloudAccount = (a: CloudAccountArgs) => request<void>('POST', '/api/cloudsync/accounts', a)
export const setCloudToken = (name: string, token: string) =>
  request<void>('PUT', `/api/cloudsync/accounts/${encodeURIComponent(name)}/token`, { token })
export const removeCloudAccount = (name: string) => request<void>('DELETE', `/api/cloudsync/accounts/${encodeURIComponent(name)}`, {})
export const saveSyncTask = (t: SyncTask, isNew: boolean) =>
  request<void>('PUT', `/api/cloudsync/tasks/${encodeURIComponent(t.name)}`, { ...t, new: isNew })
export const removeSyncTask = (name: string) => request<void>('DELETE', `/api/cloudsync/tasks/${encodeURIComponent(name)}`, {})
export const runSyncTask = (unit: string) => request<void>('POST', `/api/cloudsync/units/${encodeURIComponent(unit)}/run`, {})

export interface About {
  version: string
  os?: string
  kernel?: string
  zfs?: string
}

export const getAbout = () => request<About>('GET', '/api/about')

export interface AppCertStatus {
  host: string
  cert?: { names: string[]; issuer: string; not_before: number; not_after: number; self_signed?: boolean }
  last?: { at: number; ok: boolean; message: string }
  provider: boolean
  running: boolean
  next?: number
}

export interface NextcloudStatus {
  set: boolean
  host?: string
  port?: number
  installed: boolean
  cert?: AppCertStatus
  images: Record<string, string>
  // The version the stack runs (or a new install starts on), and the next
  // one when it is out.
  major: number
  next_major?: number
  health?: NextcloudHealth
  free_port?: number
}

// What occ says; last_cron in Unix seconds, 0 or absent: never.
export interface NextcloudHealth {
  at: number
  running: boolean
  version?: string
  maintenance: boolean
  needs_upgrade: boolean
  last_cron?: number
  error?: string
}

export interface NextcloudInstall {
  parent: string
  host: string
  port: number
  admin_user: string
  admin_password: string
}

export const getNextcloud = () => request<NextcloudStatus>('GET', '/api/nextcloud')
export const installNextcloud = (a: NextcloudInstall) => request<void>('POST', '/api/nextcloud', a)
export const stepNextcloudMajor = () => request<void>('POST', '/api/nextcloud/major', {})

export interface NextcloudFolder {
  path: string
  target: string
  name?: string
  id?: number
  everyone: boolean
  groups?: string[]
  group: string
  access: 'write' | 'read' | 'none'
}

export const getNextcloudFolders = () => request<NextcloudFolder[]>('GET', '/api/nextcloud/folders')
export const addNextcloudFolder = (f: { path: string; name: string; everyone: boolean }) => request<void>('POST', '/api/nextcloud/folders', f)
export const removeNextcloudFolder = (path: string) => request<void>('DELETE', '/api/nextcloud/folders', { path })
