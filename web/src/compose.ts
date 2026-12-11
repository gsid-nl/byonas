// A compose file as the form shows it: per service its image, restart
// policy, ports, folders and environment. The YAML text stays the source:
// read() takes what the form can show from it, write() puts the form's
// values back into the same document, so comments and everything the form
// does not know (healthchecks, networks, labels, long-syntax ports) stay as
// they were.

import { Document, isMap, parseDocument, Scalar, type YAMLMap } from 'yaml'

export interface PortRow {
  host: string
  container: string
  udp: boolean
}

export interface VolumeRow {
  host: string
  container: string
  ro: boolean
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
      const row = typeof p === 'string' || typeof p === 'number' ? parsePort(String(p)) : undefined
      if (row) svc.ports.push(row)
      else svc.keptPorts.push(p)
    }
    for (const v of (s.volumes as unknown[]) ?? []) {
      const row = typeof v === 'string' ? parseVolume(v) : undefined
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
    const ports = s.ports
      .filter((p) => p.container.trim())
      .map((p) => `${p.host.trim() ? p.host.trim() + ':' : ''}${p.container.trim()}${p.udp ? '/udp' : ''}`)
    setOrDelete(doc, [...base, 'ports'], [...ports, ...s.keptPorts])
    const volumes = s.volumes
      .filter((v) => v.container.trim())
      .map((v) => `${v.host.trim() ? v.host.trim() + ':' : ''}${v.container.trim()}${v.ro ? ':ro' : ''}`)
    setOrDelete(doc, [...base, 'volumes'], [...volumes, ...s.keptVolumes])
    const env = s.env.filter((e) => e.key.trim())
    setOrDelete(
      doc,
      [...base, 'environment'],
      s.envList ? env.map((e) => `${e.key.trim()}=${e.value}`) : Object.fromEntries(env.map((e) => [e.key.trim(), e.value])),
    )
  }
  return doc.toString({ lineWidth: 0, flowCollectionPadding: false })
}
