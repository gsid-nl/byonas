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
  other: string[] // keys the form does not show
}

export interface Compose {
  services: Service[]
  other: string[] // top-level keys besides services
}

const SHOWN = ['image', 'build', 'restart', 'ports', 'volumes', 'environment']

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

const isObj = (x: unknown): x is LongEntry => !!x && typeof x === 'object' && !Array.isArray(x)
const scalar = (x: unknown) => typeof x === 'string' || typeof x === 'number'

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
    svc.other = Object.keys(s).filter((k) => !SHOWN.includes(k))
    services.push(svc)
  }
  return { compose: { services, other: Object.keys(js).filter((k) => k !== 'services') } }
}

// setOrDelete sets a value, or removes the key for an empty one. A value
// that did not change is left alone, with its comments and quotes.
function setOrDelete(doc: Document, path: string[], value: unknown) {
  const empty =
    value === '' ||
    value == null ||
    (Array.isArray(value) && !value.length) ||
    (typeof value === 'object' && !Array.isArray(value) && !Object.keys(value as object).length)
  const cur = doc.getIn(path)
  const now = cur && typeof cur === 'object' && 'toJSON' in cur ? (cur as { toJSON(): unknown }).toJSON() : cur
  if (empty) {
    if (doc.hasIn(path)) doc.deleteIn(path)
  } else if (JSON.stringify(now ?? null) !== JSON.stringify(value)) {
    doc.setIn(path, doc.createNode(value))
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
  const map = doc.get('services') as YAMLMap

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
  }
  // Nothing changed: the text as it was, not as the yaml library would
  // write it (it re-flows long quoted strings, for one).
  if (text.trim() && JSON.stringify(doc.toJS()) === JSON.stringify(parseDocument(text).toJS())) return text
  // Lists written level with their key (key:\n- item) stay so.
  const indentSeq = !/^( *)[^\s#-][^\n]*:[ \t]*\n\1- /m.test(text)
  return doc.toString({ lineWidth: 0, flowCollectionPadding: false, indentSeq })
}
