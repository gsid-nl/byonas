// What an image and its documentation say, asked once per image while the
// page is open; and a first compose file made from it, for a new app.

import { Document } from 'yaml'
import { getImageInfo, type ImageInfo } from './api'

const asked = new Map<string, Promise<ImageInfo>>()

// imageInfo asks byonas about an image; a failure is asked again next time.
export function imageInfo(image: string): Promise<ImageInfo> {
  let p = asked.get(image)
  if (!p) {
    p = getImageInfo(image)
    p.catch(() => asked.delete(image))
    asked.set(image, p)
  }
  return p
}

// A name byonas can ask about: no half-typed tag or digest.
export const askable = (image: string) => /^[a-zA-Z0-9][a-zA-Z0-9._/:@-]*$/.test(image) && !/[:@/]$/.test(image)

const GENERIC = ['server', 'app', 'web', 'docker', 'image', 'core', 'main']

// appName is a folder name for an app of this image: jellyfin for
// lscr.io/linuxserver/jellyfin, vaultwarden for vaultwarden/server.
export function appName(image: string): string {
  const repo = image.split('@')[0].replace(/:[^/:]*$/, '')
  const parts = repo.split('/')
  let name = parts[parts.length - 1]
  if (GENERIC.includes(name) && parts.length > 1) name = parts[parts.length - 2]
  name = name.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^[-_]+|[-_]+$/g, '')
  return name || 'app'
}

// freePort is the port itself, or the first one above it that no app uses.
export function freePort(port: string, used: (p: string) => boolean): string {
  let n = Number(port)
  if (!Number.isInteger(n) || n <= 0) return port
  while (used(String(n)) && n < 65535) n++
  return String(n)
}

// hostFolder is where a folder of the app goes on the NAS by default: its
// settings next to the compose file, anything else for the user to choose.
export function hostFolder(path: string, documented: boolean): string {
  const base = path.split('/').filter(Boolean).pop() ?? ''
  if (path === '/config' || path.startsWith('/config/')) return './config'
  // A folder the image declares without docs saying what goes in it: next
  // to the compose file too.
  return documented || !base ? '' : `./${base}`
}

export interface StarterOptions {
  name: string
  usedPorts: Record<string, string>
  zone: string
}

// starter is a compose file for a new app: the image with what its docs
// say it needs (the optional parts left out), or the ports and folders the
// image itself declares when there are no docs.
export function starter(info: ImageInfo, o: StarterOptions): string {
  const svc: Record<string, unknown> = { image: info.image, restart: 'unless-stopped' }
  const taken = new Set(Object.keys(o.usedPorts))
  const extra = info.extra.filter((x) => !x.optional)
  const hostNet = extra.some((x) => x.key === 'network_mode' && x.value === 'host')

  const ports: string[] = []
  if (!hostNet) {
    for (const p of info.ports.filter((p) => !p.optional)) {
      const host = freePort(p.host || p.port, (x) => taken.has(x))
      taken.add(host)
      ports.push(`${host}:${p.port}${p.udp ? '/udp' : ''}`)
    }
  }
  if (ports.length) svc.ports = ports

  const documented = info.docs !== ''
  const volumes = info.volumes.filter((v) => !v.optional).map((v) => {
    const host = hostFolder(v.path, documented && !!v.desc)
    return host ? `${host}:${v.path}` : v.path
  })
  if (volumes.length) svc.volumes = volumes

  const env: Record<string, string> = {}
  for (const e of info.env) {
    const always = ['TZ', 'PUID', 'PGID'].includes(e.name)
    if (e.optional && !always) continue
    env[e.name] = e.name === 'TZ' && o.zone ? o.zone : (e.value ?? '')
  }
  if (Object.keys(env).length) svc.environment = env

  const devices = info.devices.filter((d) => !d.optional).map((d) => `${d.path}:${d.path}`)
  if (devices.length) svc.devices = devices
  for (const x of extra) {
    if (x.key === 'cap_add' || x.key === 'security_opt') {
      const list = (svc[x.key] as unknown[] | undefined) ?? []
      list.push(x.value)
      svc[x.key] = list
    } else {
      svc[x.key] = x.value
    }
  }
  const doc = new Document({ services: { [o.name]: svc } })
  return doc.toString({ lineWidth: 0, flowCollectionPadding: false })
}
