// A compose file as the form shows it: per service its image, restart
// policy, ports, folders and environment. The YAML text stays the source:
// read() takes what the form can show from it, write() puts the form's
// values back into the same document, so comments and everything the form
// does not know (healthchecks, networks, labels, the options of a long
// form port or folder) stay as they were.

import { Document, isMap, parseDocument, Scalar, type YAMLMap } from 'yaml'

type LongEntry = Record<string, unknown>

export interface PortRow {
  host: string // [address:]port on the NAS
  container: string
  udp: boolean
  long?: LongEntry // written in long form (target:, published:): written back so
}

export interface VolumeRow {
  host: string // folder on the NAS, or the name of a Docker volume
  container: string
  ro: boolean
  long?: LongEntry // written in long form (type:, source:, target:): written back so
}

export interface EnvRow {
  key: string
  value: string
}

export interface Service {
  name: string
  orig: string // its name in the text, '' for a new one
  image: string
  build: string // what it builds from, '' when it uses an image
  restart: string
  ports: PortRow[]
  volumes: VolumeRow[]
  env: EnvRow[]
  envList: boolean // environment written as a list (KEY=value), not a map
  keptPorts: unknown[] // entries the form cannot show, written back as they are
  keptVolumes: unknown[]
  devices: unknown[] // devices, as written: the graphics chips are among them
  groups: unknown[] // group_add
  reservations: unknown[] // deploy.resources.reservations.devices: NVIDIA cards
  nvidia: string // how it has an NVIDIA card in a way only the text can change: gpus, runtime or devices
  other: string[] // keys the form does not show
}

export interface Compose {
  services: Service[]
  other: string[] // top-level keys besides services
}

const SHOWN = ['image', 'build', 'restart', 'ports', 'volumes', 'environment']

const RESERVATIONS = ['deploy', 'resources', 'reservations', 'devices']

export function newService(name: string): Service {
  return {
    name,
    orig: '',
    image: '',
    build: '',
    restart: 'unless-stopped',
    ports: [],
    volumes: [],
    env: [],
    envList: false,
    keptPorts: [],
    keptVolumes: [],
    devices: [],
    groups: [],
    reservations: [],
    nvidia: '',
    other: [],
  }
}

function parsePort(p: string): PortRow | undefined {
  const [spec, proto = 'tcp'] = p.split('/')
  if (proto !== 'tcp' && proto !== 'udp') return undefined
  const parts = spec.split(':')
  if (parts.length > 3 || spec.includes('[')) return undefined
  const container = parts.pop()!
  return { host: parts.join(':'), container, udp: proto === 'udp' }
}

export const isObj = (x: unknown): x is LongEntry => !!x && typeof x === 'object' && !Array.isArray(x)
const scalar = (x: unknown) => typeof x === 'string' || typeof x === 'number'
const list = (x: unknown): unknown[] => (Array.isArray(x) ? x : [])

// valueAt is the value at a path of plain objects, undefined when it stops.
const valueAt = (x: unknown, path: string[]): unknown => path.reduce<unknown>((v, k) => (isObj(v) ? v[k] : undefined), x)

// isNvidiaReservation: a reservation for NVIDIA cards has driver nvidia, or
// asks for any GPU without naming a driver.
export const isNvidiaReservation = (r: unknown): r is LongEntry =>
  isObj(r) && (r.driver === 'nvidia' || (r.driver == null && list(r.capabilities).includes('gpu')))

// deviceSource is the device on the NAS of an entry of devices.
export const deviceSource = (d: unknown): string => (typeof d === 'string' ? d.split(':')[0] : isObj(d) && typeof d.source === 'string' ? d.source : '')

// parseLongPort reads a port in long form: target, published, protocol,
// host_ip. Other keys (mode, name) stay in the entry.
function parseLongPort(p: LongEntry): PortRow | undefined {
  if (!scalar(p.target) || (p.published != null && !scalar(p.published)) || (p.host_ip != null && typeof p.host_ip !== 'string')) return undefined
  if (p.protocol != null && p.protocol !== 'tcp' && p.protocol !== 'udp') return undefined
  const published = p.published == null ? '' : String(p.published)
  return { host: p.host_ip ? `${p.host_ip}:${published}` : published, container: String(p.target), udp: p.protocol === 'udp', long: p }
}

// The extra options of a long form port, for the form to name.
export function portExtras(r: PortRow): string[] {
  if (!r.long) return []
  return Object.entries(r.long)
    .filter(([k, v]) => !['target', 'published', 'protocol', 'host_ip'].includes(k) && !(k === 'mode' && v === 'ingress'))
    .map(([k, v]) => `${k} ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`)
}

// isPath says whether a volume's source is a folder on the NAS rather than
// the name of a Docker volume.
export const isPath = (host: string) => /^[/.~$]/.test(host)

// parseLongVolume reads a folder in long form: a bind mount or a volume,
// with source, target and read_only. Its options (bind:, volume:) stay in
// the entry.
function parseLongVolume(v: LongEntry): VolumeRow | undefined {
  if (v.type !== 'bind' && v.type !== 'volume') return undefined // tmpfs, image, npipe: kept as written
  if (typeof v.target !== 'string' || (v.source != null && typeof v.source !== 'string')) return undefined
  if (v.read_only != null && typeof v.read_only !== 'boolean') return undefined
  return { host: (v.source as string) ?? '', container: v.target, ro: v.read_only === true, long: v }
}

// Options that are what Docker does anyway; the form does not name them.
const DEFAULTS: Record<string, unknown> = { propagation: 'rprivate', create_host_path: false, nocopy: false }

// The extra options of a long form folder, for the form to name.
export function volumeExtras(r: VolumeRow): string[] {
  if (!r.long) return []
  const out: string[] = []
  for (const [k, v] of Object.entries(r.long)) {
    if (['type', 'source', 'target', 'read_only'].includes(k)) continue
    if (isObj(v)) {
      for (const [ok, ov] of Object.entries(v)) if (DEFAULTS[ok] !== ov) out.push(`${ok} ${String(ov)}`)
    } else {
      out.push(`${k} ${String(v)}`)
    }
  }
  return out
}

// describe names an entry the form cannot show, in one line.
export function describe(x: unknown): string {
  if (!isObj(x)) return String(x)
  const from = x.source ?? x.published ?? ''
  const to = x.target ?? ''
  const kind = x.type ?? x.protocol ?? ''
  const rest = Object.entries(x)
    .filter(([k]) => !['source', 'published', 'target', 'type', 'protocol'].includes(k))
    .map(([k, v]) => `${k} ${isObj(v) ? Object.entries(v).map(([a, b]) => `${a} ${String(b)}`).join(', ') : String(v)}`)
  const where = from ? `${String(from)} → ${String(to)}` : to ? `at ${String(to)}` : ''
  return [kind, where, rest.length ? `(${rest.join('; ')})` : ''].filter(Boolean).join(' ')
}

function parseVolume(v: string): VolumeRow | undefined {
  const parts = v.split(':')
  if (parts.length === 1) return { host: '', container: v, ro: false }
  if (parts.length === 2) return { host: parts[0], container: parts[1], ro: false }
  if (parts.length === 3 && (parts[2] === 'ro' || parts[2] === 'rw')) return { host: parts[0], container: parts[1], ro: parts[2] === 'ro' }
  return undefined // SELinux labels, propagation, Windows paths: kept as text
}

// read returns what the form shows of a compose file, or why it cannot.
export function read(text: string): { compose?: Compose; error?: string } {
  const doc = parseDocument(text)
  if (doc.errors.length) return { error: doc.errors[0].message }
  const js = (doc.toJS() ?? {}) as Record<string, unknown>
  if (typeof js !== 'object' || Array.isArray(js)) return { error: 'the file is not a map of settings' }
  const raw = js.services ?? {}
  if (typeof raw !== 'object' || Array.isArray(raw)) return { error: 'services is not a map' }

  const services: Service[] = []
  for (const [name, value] of Object.entries(raw as Record<string, unknown>)) {
    const s = (value ?? {}) as Record<string, unknown>
    const svc = newService(name)
    svc.orig = name
    svc.image = s.image == null ? '' : String(s.image)
    svc.build = s.build == null ? '' : typeof s.build === 'string' ? s.build : 'a Dockerfile'
    svc.restart = s.restart == null ? '' : String(s.restart)
    for (const p of (s.ports as unknown[]) ?? []) {
      const row = scalar(p) ? parsePort(String(p)) : isObj(p) ? parseLongPort(p) : undefined
      if (row) svc.ports.push(row)
      else svc.keptPorts.push(p)
    }
    for (const v of (s.volumes as unknown[]) ?? []) {
      const row = typeof v === 'string' ? parseVolume(v) : isObj(v) ? parseLongVolume(v) : undefined
      if (row) svc.volumes.push(row)
      else svc.keptVolumes.push(v)
    }
    const env = s.environment
    if (Array.isArray(env)) {
      svc.envList = true
      for (const e of env) {
        const [key, ...rest] = String(e).split('=')
        svc.env.push({ key, value: rest.join('=') })
      }
    } else if (env && typeof env === 'object') {
      for (const [key, v] of Object.entries(env)) svc.env.push({ key, value: v == null ? '' : String(v) })
    }
    svc.devices = [...list(s.devices)]
    svc.groups = [...list(s.group_add)]
    svc.reservations = [...list(valueAt(s, RESERVATIONS))]
    if (s.gpus != null) svc.nvidia = 'gpus'
    else if (s.runtime === 'nvidia') svc.nvidia = 'runtime'
    else if (svc.devices.some((d) => deviceSource(d).startsWith('nvidia.com/gpu='))) svc.nvidia = 'devices'
    svc.other = Object.keys(s).filter((k) => !SHOWN.includes(k) && !(k === 'deploy' && onlyNvidia(s.deploy)))
    services.push(svc)
  }
  return { compose: { services, other: Object.keys(js).filter((k) => k !== 'services') } }
}

// setOrDelete sets a value, or removes the key for an empty one. A value
// that did not change is left alone, with its comments and quotes.
function setOrDelete(doc: Document, path: string[], value: unknown) {
  const isEmpty = (v: unknown) => v === '' || v == null || (typeof v === 'object' && !Object.keys(v).length)
  const empty = isEmpty(value)
  const cur = doc.getIn(path)
  const now = cur && typeof cur === 'object' && 'toJSON' in cur ? (cur as { toJSON(): unknown }).toJSON() : cur
  if (empty) {
    // An empty list the file already had stays: the form changed nothing.
    if (doc.hasIn(path) && !isEmpty(now)) doc.deleteIn(path)
  } else if (JSON.stringify(now ?? null) !== JSON.stringify(value)) {
    doc.setIn(path, doc.createNode(value))
  }
}

// onlyNvidia: deploy holds nothing but a reservation for NVIDIA cards.
function onlyNvidia(deploy: unknown): boolean {
  const found = list(valueAt(deploy, RESERVATIONS.slice(1)))
  let at = deploy
  for (const k of RESERVATIONS.slice(1)) {
    if (!isObj(at) || Object.keys(at).join() !== k) return false
    at = at[k]
  }
  return found.length > 0 && found.every(isNvidiaReservation)
}

// setReservations writes deploy.resources.reservations.devices, the maps
// around it made when they are not there and gone when nothing is left in
// them.
function setReservations(doc: Document, base: string[], was: unknown, now: unknown[]) {
  const path = [...base, ...RESERVATIONS]
  if (JSON.stringify(list(valueAt(was, RESERVATIONS))) === JSON.stringify(now)) return
  if (now.length) {
    for (let n = 1; n < RESERVATIONS.length; n++) {
      const at = [...base, ...RESERVATIONS.slice(0, n)]
      if (!isMap(doc.getIn(at))) doc.setIn(at, doc.createNode(valueAt(was, RESERVATIONS.slice(0, n)) ?? {}))
    }
    doc.setIn(path, doc.createNode(now))
    return
  }
  doc.deleteIn(path)
  for (let n = RESERVATIONS.length - 1; n > 0; n--) {
    const at = [...base, ...RESERVATIONS.slice(0, n)]
    const node = doc.getIn(at)
    if (!isMap(node) || node.items.length) return
    doc.deleteIn(at)
  }
}

// sameType keeps a number a number: published: 8096 stays a number,
// published: "8096" a string.
function sameType(was: unknown, now: string): string | number {
  return typeof was !== 'string' && /^\d+$/.test(now) ? Number(now) : now
}

// writePort writes a row: short form, or long form when it was written so,
// with the keys it had in their order.
function writePort(p: PortRow): unknown {
  const host = p.host.trim()
  const container = p.container.trim()
  if (!p.long) return `${host ? host + ':' : ''}${container}${p.udp ? '/udp' : ''}`
  const out: LongEntry = { ...p.long }
  const i = host.lastIndexOf(':')
  const ip = i >= 0 ? host.slice(0, i) : ''
  const published = i >= 0 ? host.slice(i + 1) : host
  out.target = sameType(p.long.target, container)
  if (published) out.published = sameType(p.long.published, published)
  else delete out.published
  if (ip) out.host_ip = ip
  else delete out.host_ip
  if (p.udp) out.protocol = 'udp'
  else if ('protocol' in out) out.protocol = 'tcp'
  return out
}

// writeVolume writes a row: short form, or long form when it was written
// so. A source that is no longer a path makes it a volume, and the other
// way round; the options of the old type go.
function writeVolume(v: VolumeRow): unknown {
  const host = v.host.trim()
  const container = v.container.trim()
  if (!v.long) return `${host ? host + ':' : ''}${container}${v.ro ? ':ro' : ''}`
  const out: LongEntry = { ...v.long }
  const type = host && isPath(host) ? 'bind' : 'volume'
  if (out.type !== type) {
    delete out[out.type as string]
    out.type = type
  }
  if (host) out.source = host
  else delete out.source
  out.target = container
  if (v.ro) out.read_only = true
  else if ('read_only' in out) out.read_only = false
  return out
}

// write puts the form's values into the compose file text.
export function write(text: string, c: Compose): string {
  const doc = text.trim() ? parseDocument(text) : new Document({})
  if (doc.errors.length) return text // the form is not shown for such a file
  if (!isMap(doc.get('services'))) doc.set('services', doc.createNode({}))
  const before = valueAt(doc.toJS(), ['services'])
  const map = doc.get('services') as YAMLMap

  const was = new Map(c.services.map((s) => [s, s.orig ? valueAt(before, [s.orig]) : undefined]))

  // Services gone from the form, then renamed ones.
  const kept = new Set(c.services.map((s) => s.orig).filter(Boolean))
  for (const item of [...map.items]) {
    const key = String((item.key as Scalar).value ?? item.key)
    if (!kept.has(key)) map.delete(key)
  }
  for (const s of c.services) {
    if (s.orig && s.orig !== s.name && s.name && !map.has(s.name)) {
      const pair = map.items.find((i) => String((i.key as Scalar).value ?? i.key) === s.orig)
      if (pair) pair.key = doc.createNode(s.name) as Scalar
      s.orig = s.name
    }
  }

  for (const s of c.services) {
    if (!s.name) continue
    const base = ['services', s.name]
    if (!s.orig) {
      if (!map.has(s.name)) map.set(s.name, doc.createNode({}))
      s.orig = s.name
    }
    if (!isMap(doc.getIn(base))) doc.setIn(base, doc.createNode({}))
    const svc = doc.getIn(base) as YAMLMap
    if (s.build) {
      // what it builds from is set in the text
    } else if (s.image && !svc.has('image')) {
      svc.items.unshift(doc.createPair('image', s.image)) // image first, as people write it
    } else {
      setOrDelete(doc, [...base, 'image'], s.image)
    }
    setOrDelete(doc, [...base, 'restart'], s.restart)
    const ports = s.ports.filter((p) => p.container.trim()).map(writePort)
    setOrDelete(doc, [...base, 'ports'], [...ports, ...s.keptPorts])
    const volumes = s.volumes.filter((v) => v.container.trim()).map(writeVolume)
    setOrDelete(doc, [...base, 'volumes'], [...volumes, ...s.keptVolumes])
    const env = s.env.filter((e) => e.key.trim())
    setOrDelete(
      doc,
      [...base, 'environment'],
      s.envList ? env.map((e) => `${e.key.trim()}=${e.value}`) : Object.fromEntries(env.map((e) => [e.key.trim(), e.value])),
    )
    setOrDelete(doc, [...base, 'devices'], s.devices)
    setOrDelete(doc, [...base, 'group_add'], s.groups)
    setReservations(doc, base, was.get(s), s.reservations)
  }
  // Nothing changed: the text as it was, not as the yaml library would
  // write it (it re-flows long quoted strings, for one).
  if (text.trim() && JSON.stringify(doc.toJS()) === JSON.stringify(parseDocument(text).toJS())) return text
  // Lists written level with their key (key:\n- item) stay so.
  const indentSeq = !/^( *)[^\s#-][^\n]*:[ \t]*\n\1- /m.test(text)
  return doc.toString({ lineWidth: 0, flowCollectionPadding: false, indentSeq })
}

// Access is something a service may do on the NAS beyond its own
// container. full: with it the app can take over the whole NAS, as root
// can. The same rules as internal/stacks/access.go, which the Apps page
// shows.
export interface Access {
  service: string
  what: string
  full: boolean
}

const SYSTEM_DIRS = ['/etc', '/root', '/boot', '/usr', '/bin', '/sbin', '/lib', '/lib64', '/var/lib/docker', '/proc', '/sys', '/dev', '/run', '/var/run']
const FULL_CAPS = ['ALL', 'SYS_ADMIN', 'SYS_MODULE', 'SYS_PTRACE', 'SYS_RAWIO', 'DAC_READ_SEARCH', 'BPF']
// What Docker gives every container: adding one, as a file that drops ALL
// first does, is nothing beyond a normal container.
const DOCKER_CAPS = ['AUDIT_WRITE', 'CHOWN', 'DAC_OVERRIDE', 'FOWNER', 'FSETID', 'KILL', 'MKNOD', 'NET_BIND_SERVICE', 'NET_RAW', 'SETFCAP', 'SETGID', 'SETPCAP', 'SETUID', 'SYS_CHROOT']
const UNCONFINED = ['seccomp:unconfined', 'seccomp=unconfined', 'apparmor:unconfined', 'apparmor=unconfined', 'label:disable', 'label=disable']

// cleanPath is path.Clean for an absolute path.
function cleanPath(p: string): string {
  const out: string[] = []
  for (const part of p.split('/')) {
    if (part === '' || part === '.') continue
    if (part === '..') out.pop()
    else out.push(part)
  }
  return '/' + out.join('/')
}

// hostPath is the folder or file on the NAS a volume binds, '' for a
// named volume or one it cannot tell.
function hostPath(v: unknown): string {
  let src = ''
  if (typeof v === 'string') {
    if (!v.includes(':')) return ''
    src = v.split(':')[0]
  } else if (isObj(v)) {
    if (v.type !== 'bind' || typeof v.source !== 'string') return ''
    src = v.source
  }
  return src.startsWith('/') ? cleanPath(src) : ''
}

// access says what each service of a compose file may do on the NAS; a
// file it cannot read gives nothing.
export function access(text: string): Access[] {
  const doc = parseDocument(text)
  if (doc.errors.length) return []
  const js = doc.toJS() as { services?: unknown } | null
  const services = js && typeof js === 'object' ? js.services : undefined
  if (!isObj(services)) return []
  const out: Access[] = []
  for (const name of Object.keys(services).sort()) {
    const s = services[name]
    if (!isObj(s)) continue
    const add = (full: boolean, what: string) => out.push({ service: name, what, full })
    if (s.privileged === true) add(true, 'runs privileged: it can do anything root can on the NAS')
    for (const v of Array.isArray(s.volumes) ? s.volumes : []) {
      const src = hostPath(v)
      if (src === '') continue
      if (src === '/var/run/docker.sock' || src === '/run/docker.sock') add(true, `controls Docker (${src}), and with it the whole NAS`)
      else if (src === '/') add(true, 'sees every file of the NAS (/)')
      else if (SYSTEM_DIRS.some((d) => src === d || src.startsWith(d + '/'))) add(true, `sees the system folder ${src}`)
    }
    if (s.pid === 'host') add(true, 'sees and can signal every process on the NAS (pid: host)')
    const caps = list(s.cap_add)
      .map((c) => String(c).toUpperCase().replace(/^CAP_/, ''))
      .filter((c) => !DOCKER_CAPS.includes(c))
    if (caps.length) add(caps.some((c) => FULL_CAPS.includes(c)), `has extra powers: ${caps.join(', ')}`)
    for (const o of Array.isArray(s.security_opt) ? s.security_opt : []) {
      if (UNCONFINED.includes(String(o))) add(true, `runs without the kernel's limits on containers (${o})`)
    }
    if (s.network_mode === 'host') add(false, "uses the NAS's network directly, not just the ports it publishes")
    // Not a graphics chip: it converts video and opens nothing else of the NAS.
    const devs = list(s.devices)
      .map(deviceSource)
      .filter((d) => d && !/^(\/dev\/dri(\/|$)|nvidia\.com\/gpu=)/.test(d))
    if (devs.length) add(false, `uses the devices ${devs.join(', ')}`)
  }
  return out
}
