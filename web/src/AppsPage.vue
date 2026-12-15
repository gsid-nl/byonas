<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  checkUpdates,
  getDatasets,
  getNextcloud,
  getStackLogs,
  getStacks,
  stackAction,
  Unauthorized,
  type Container,
  type ImageInfo,
  type Stack,
  type StackAction,
  type UpdateState,
} from './api'
import { ChevronRight, Download, Play, Plus, RotateCw, Search, Square } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { cn } from '@/lib/utils'
import LogView from './components/LogView.vue'
import Notice from './components/Notice.vue'
import PageHead from './components/PageHead.vue'
import Segmented from './components/Segmented.vue'
import SortButton from './components/SortButton.vue'
import StateBadge, { type StateKind } from './components/StateBadge.vue'
import { ago, bytes, duration, moment } from './format'
import ComposeDialog from './ComposeDialog.vue'
import ImageWizard from './ImageWizard.vue'
import { useLive } from './live'

// Apps are Docker Compose stacks: one folder per app in /opt/stacks, as
// Dockge keeps them. One row per app, filtered and sorted; a row opens to
// its containers, logs and compose file. Starting, stopping and updating run
// in the background on the NAS; the row shows how it went.

const emit = defineEmits<{ unauthorized: [] }>()

const NEW_APP = `services:
  app:
    restart: unless-stopped
`

const stacks = ref<Stack[] | null>(null)
const error = ref('')
const busy = ref('') // the stack an action is being sent for, or 'check'

// The view, kept between visits.
type Filter = 'all' | 'running' | 'stopped' | 'problems' | 'updates'
type SortKey = 'name' | 'status' | 'memory' | 'cpu' | 'update'
const VIEW_KEY = 'byonas-apps'
const saved = (() => {
  try {
    return JSON.parse(localStorage.getItem(VIEW_KEY) ?? '{}')
  } catch {
    return {}
  }
})()
const filter = ref<Filter>(saved.filter ?? 'all')
const sortKey = ref<SortKey>(saved.sort ?? 'name')
const sortDesc = ref<boolean>(saved.desc ?? false)
const query = ref('')
watch([filter, sortKey, sortDesc], () =>
  localStorage.setItem(VIEW_KEY, JSON.stringify({ filter: filter.value, sort: sortKey.value, desc: sortDesc.value })),
)

// The open row and what its detail shows.
const open = ref('')
const logs = ref({ output: '', lines: 300, loading: false })
// The compose dialog: an app's name, or '' for a new app.
const editing = ref<{ name: string; dir: string; running: boolean; template?: string; initialName?: string; info?: ImageInfo | null } | null>(null)
// The search for an image a new app starts from.
const wizard = ref(false)
const detailError = ref('')

// What the compose editor suggests and warns about: the datasets as
// folders, and the ports other apps publish already.
const folders = ref<string[]>([])
function loadFolders() {
  getDatasets()
    .then((ds) => (folders.value = ds.filter((d) => d.mounted && d.mountpoint).map((d) => d.mountpoint!)))
    .catch(() => {})
}
function usedPorts(except = ''): Record<string, string> {
  const out: Record<string, string> = {}
  for (const s of all.value ?? [])
    if (s.name !== except) for (const c of s.containers) for (const p of c.ports) out[p.split('->')[0]] = s.name
  return out
}

function edit(s: Stack | null) {
  loadFolders()
  editing.value = s ? { name: s.name, dir: s.dir, running: s.state === 'running' || s.state === 'partial' } : { name: '', dir: '', running: false }
}

function newApp() {
  loadFolders()
  wizard.value = true
}

function fromImage(p: { name: string; template: string; info: ImageInfo | null }) {
  wizard.value = false
  editing.value = { name: '', dir: '', running: false, template: p.template, initialName: p.name, info: p.info }
}


const key = (s: Stack) => `${s.name}@${s.dir}`
const jobRunning = (s: Stack) => !!s.job && !s.job.ended
const current = computed(() => stacks.value?.find((s) => key(s) === open.value))

const JOB_WORDS: Record<string, [string, string]> = {
  up: ['Starting', 'Started'],
  stop: ['Stopping', 'Stopped'],
  restart: ['Restarting', 'Restarted'],
  down: ['Removing the containers', 'Removed the containers'],
  update: ['Updating', 'Updated'],
}

function status(s: Stack): { text: string; cls: StateKind; rank: number } {
  if (jobRunning(s)) return { text: `${JOB_WORDS[s.job!.action]?.[0] ?? 'Working'}…`, cls: 'info', rank: 0 }
  if (s.problems.length) return { text: 'Problem', cls: 'warn', rank: 1 }
  switch (s.state) {
    case 'running':
      return { text: 'Running', cls: 'ok', rank: 3 }
    case 'partial':
      return { text: 'Partly running', cls: 'warn', rank: 2 }
    case 'stopped':
      return { text: 'Stopped', cls: '', rank: 4 }
    default:
      return { text: 'Not started', cls: '', rank: 5 }
  }
}

// Updates, most pressing first.
const UPDATE_ORDER: UpdateState[] = ['available', 'restart', 'error', 'unchecked', 'current', 'local', 'pinned']
const UPDATE_WORDS: Record<UpdateState, string> = {
  available: 'Update',
  restart: 'Restart to apply',
  error: 'Check failed',
  unchecked: 'Not checked',
  current: 'Up to date',
  local: 'Built here',
  pinned: 'Pinned',
}
const UPDATE_HELP: Record<UpdateState, string> = {
  available: 'The registry has a newer image. Update pulls it and restarts the app.',
  restart: 'A newer image is downloaded but the app still runs the old one. Update or Restart applies it.',
  error: 'The registry could not be asked',
  unchecked: 'The registry has not been asked yet',
  current: 'The image is the newest the registry has',
  local: 'Built on this machine: there is no registry to ask',
  pinned: 'The compose file names the image by digest, so it never changes',
}

function stackUpdate(s: Stack): UpdateState | undefined {
  return s.containers.map((c) => c.update).sort((a, b) => UPDATE_ORDER.indexOf(a) - UPDATE_ORDER.indexOf(b))[0]
}

function updateTitle(u: UpdateState, cs: Container[]): string {
  const errs = cs.filter((c) => c.update_error).map((c) => c.update_error)
  const checked = Math.max(0, ...cs.map((c) => c.checked ?? 0))
  const help = UPDATE_HELP[u].replace(/\.$/, '')
  return [help + (errs.length ? `: ${errs[0]}` : '.'), checked ? `Checked ${ago(checked)}.` : ''].filter(Boolean).join(' ')
}

// The container a row stands for: the one people reach, else the first.
// How long an app runs: since the last start of its running containers;
// or, when it is stopped, since when.
function since(s: Stack): { text: string; title: string } | undefined {
  if (jobRunning(s)) return undefined
  const up = s.containers.filter((c) => c.state === 'running' && c.started)
  if (up.length) {
    const t = Math.max(...up.map((c) => c.started!))
    return { text: `up ${duration(Date.now() / 1000 - t)}`, title: `Started ${moment(t)}` }
  }
  const down = s.containers.filter((c) => c.finished)
  if (s.state === 'stopped' && down.length) {
    const t = Math.max(...down.map((c) => c.finished!))
    return { text: `stopped ${ago(t)}`, title: `Stopped ${moment(t)}` }
  }
  return undefined
}

// The container a stack's row speaks for: the service named after the
// stack, else the one people reach (its proxy may be another).
function main(s: Stack): Container | undefined {
  return s.containers.find((c) => c.service === s.name) ?? s.containers.find((c) => c.endpoints.length || c.ports.length) ?? s.containers[0]
}

const memory = (cs: Container[]) => cs.reduce((n, c) => n + (c.memory ?? 0), 0)
function cpu(cs: Container[]): number | undefined {
  const read = cs.filter((c) => c.cpu !== undefined)
  return read.length ? read.reduce((n, c) => n + c.cpu!, 0) : undefined
}
const percent = (n: number) => `${n < 10 ? n.toFixed(1) : Math.round(n)}%`

// Where an app is reached: names a reverse proxy serves first, then
// published TCP ports on this NAS.
function links(cs: Container[]): { href: string; text: string }[] {
  const out: { href: string; text: string }[] = []
  const add = (href: string, text: string) => out.some((l) => l.href === href) || out.push({ href, text })
  for (const c of cs) for (const e of c.endpoints) add(e, e.replace(/^https:\/\//, ''))
  for (const c of cs)
    for (const p of c.ports) {
      if (!p.endsWith('/tcp')) continue
      const port = p.split('->')[0]
      add(`http://${window.location.hostname}:${port}/`, `:${port}`)
    }
  return out
}

const shortImage = (ref: string) => ref.replace(/^docker\.io\//, '').replace(/^library\//, '')

function matches(s: Stack, f: Filter): boolean {
  switch (f) {
    case 'running':
      return s.state === 'running' || s.state === 'partial'
    case 'stopped':
      return s.state === 'stopped' || s.state === 'down'
    case 'problems':
      return s.problems.length > 0 || (!!s.job && !!s.job.ended && !s.job.ok)
    case 'updates':
      return s.containers.some((c) => c.update === 'available' || c.update === 'restart')
    default:
      return true
  }
}

const FILTERS: { id: Filter; label: string }[] = [
  { id: 'all', label: 'All' },
  { id: 'running', label: 'Running' },
  { id: 'stopped', label: 'Stopped' },
  { id: 'problems', label: 'Problems' },
  { id: 'updates', label: 'Updates' },
]
const filterOptions = computed(() =>
  FILTERS.map((f) => ({ value: f.id, label: f.label, count: stacks.value?.filter((s) => matches(s, f.id)).length ?? 0 })),
)
const hasUpdate = (s: Stack) => stackUpdate(s) === 'available' || stackUpdate(s) === 'restart'

function searchText(s: Stack): string {
  return [s.name, s.dir, ...s.containers.flatMap((c) => [c.name, c.image, c.version ?? '', ...c.endpoints, ...c.ports])]
    .join(' ')
    .toLowerCase()
}

const rows = computed(() => {
  const q = query.value.trim().toLowerCase()
  const list = (stacks.value ?? []).filter((s) => matches(s, filter.value) && (!q || searchText(s).includes(q)))
  const dir = sortDesc.value ? -1 : 1
  const by: Record<SortKey, (a: Stack, b: Stack) => number> = {
    name: (a, b) => a.name.localeCompare(b.name),
    status: (a, b) => status(a).rank - status(b).rank,
    memory: (a, b) => memory(a.containers) - memory(b.containers),
    cpu: (a, b) => (cpu(a.containers) ?? -1) - (cpu(b.containers) ?? -1),
    update: (a, b) =>
      UPDATE_ORDER.indexOf(stackUpdate(a) ?? 'pinned') - UPDATE_ORDER.indexOf(stackUpdate(b) ?? 'pinned'),
  }
  return list.sort((a, b) => by[sortKey.value](a, b) * dir || a.name.localeCompare(b.name))
})

function sortBy(k: SortKey) {
  if (sortKey.value === k) sortDesc.value = !sortDesc.value
  else {
    sortKey.value = k
    sortDesc.value = k === 'memory' || k === 'cpu' // biggest first
  }
}
const ariaSort = (k: SortKey) => (sortKey.value !== k ? 'none' : sortDesc.value ? 'descending' : 'ascending')

// Classes used more than once below. On a phone only the app and its state
// show; the rest moves into the opened row.
const sub = 'block text-xs font-normal text-muted-foreground'
const hide = { version: 'max-xl:hidden', endpoint: 'max-xl:hidden', usage: 'max-sm:hidden', update: 'max-xl:hidden', actions: 'max-lg:hidden' }
const num = 'text-right whitespace-nowrap tabular-nums'
const link = 'text-primary hover:underline'

const lastChecked = computed(() =>
  Math.max(0, ...(stacks.value ?? []).flatMap((s) => s.containers.map((c) => c.checked ?? 0))),
)

function fail(e: unknown, target = error) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else target.value = (e as Error).message
}

// The stacks of /opt/stacks and elsewhere, and all of them: Nextcloud as
// byonas set it up lives on the Cloud page, not among the apps, but its
// ports still count as taken.
const all = ref<Stack[] | null>(null)
const cloudHidden = ref(false)

async function load() {
  try {
    const list = await getStacks()
    const cloud = list.some((s) => s.name === 'nextcloud' && s.managed) ? await getNextcloud() : null
    cloudHidden.value = !!cloud?.set
    all.value = list
    stacks.value = cloudHidden.value ? list.filter((s) => !(s.name === 'nextcloud' && s.managed)) : list
    error.value = ''
  } catch (e) {
    fail(e)
  }
}

// Every 2 seconds while a job runs, else every 5.
useLive(load, () => (stacks.value?.some(jobRunning) ? 2_000 : 5_000))

async function act(s: Stack, action: StackAction) {
  busy.value = key(s)
  error.value = ''
  try {
    await stackAction(s.name, action)
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function check() {
  busy.value = 'check'
  error.value = ''
  try {
    await checkUpdates()
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function toggle(s: Stack) {
  if (open.value === key(s)) {
    open.value = ''
    return
  }
  open.value = key(s)
  detailError.value = ''
  logs.value = { output: '', lines: 300, loading: false }
  loadLogs()
}

async function loadLogs() {
  const s = current.value
  if (!s?.managed || !s.containers.length) return
  detailError.value = ''
  try {
    logs.value.loading = true
    const { output } = await getStackLogs(s.name, logs.value.lines)
    logs.value.output = output || '(no output yet)'
  } catch (e) {
    fail(e, detailError)
  } finally {
    logs.value.loading = false
  }
}

// The open logs follow along, quietly.
async function liveLogs() {
  const s = current.value
  if (!s?.managed || !s.containers.length || logs.value.loading) return
  try {
    const { output } = await getStackLogs(s.name, logs.value.lines)
    if (current.value && key(current.value) === key(s)) logs.value.output = output || '(no output yet)'
  } catch {
    // The next run tries again; Refresh shows what is wrong.
  }
}
useLive(liveLogs, 5_000)

async function onSaved() {
  await load()
}

function applyNow(name: string) {
  const s = stacks.value?.find((x) => x.name === name)
  if (s) act(s, 'up')
}
</script>

<template>
  <PageHead title="Apps">
    <p class="text-muted-foreground">
      Docker Compose stacks, one folder per app in /opt/stacks. byonas adds no files of its own: each folder also works with plain docker compose.
      <template v-if="cloudHidden">Nextcloud is under <a href="#cloud/nextcloud" :class="link">Cloud</a>.</template>
    </p>
    <template #actions>
      <Button variant="outline" size="lg" @click="newApp"><Plus />New app</Button>
    </template>
  </PageHead>

  <Notice v-if="error" kind="bad">{{ error }}</Notice>

  <Card class="gap-0 py-0">
    <div class="flex flex-wrap items-center gap-3 border-b p-3">
      <div class="relative min-w-48 flex-1">
        <Search class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <Input v-model="query" type="search" class="pl-8" placeholder="Filter by name, image or address" aria-label="Filter apps" />
      </div>
      <Segmented v-model="filter" aria-label="Show" :options="filterOptions" />
      <div class="ml-auto flex flex-wrap items-center gap-3">
        <span v-if="lastChecked" class="text-xs text-muted-foreground">Updates checked {{ ago(lastChecked) }}</span>
        <Button variant="outline" size="sm" :disabled="busy === 'check'" @click="check">
          <RotateCw />{{ busy === 'check' ? 'Checking…' : 'Check for updates' }}
        </Button>
      </div>
    </div>

    <Table v-if="stacks?.length">
      <TableHeader>
        <TableRow>
          <TableHead :aria-sort="ariaSort('name')"><SortButton :active="sortKey === 'name'" :desc="sortDesc" @click="sortBy('name')">App</SortButton></TableHead>
          <TableHead class="w-36" :aria-sort="ariaSort('status')"><SortButton :active="sortKey === 'status'" :desc="sortDesc" @click="sortBy('status')">Status</SortButton></TableHead>
          <TableHead :class="[hide.version, 'w-40']">Version</TableHead>
          <TableHead :class="[hide.endpoint, 'w-40']">Endpoint</TableHead>
          <TableHead :class="[hide.usage, 'w-28 text-right']" :aria-sort="ariaSort('memory')">
            <SortButton :active="sortKey === 'memory'" :desc="sortDesc" @click="sortBy('memory')">Memory</SortButton>
          </TableHead>
          <TableHead :class="[hide.usage, 'w-20 text-right']" :aria-sort="ariaSort('cpu')">
            <SortButton :active="sortKey === 'cpu'" :desc="sortDesc" @click="sortBy('cpu')">CPU</SortButton>
          </TableHead>
          <TableHead :class="[hide.update, 'w-28']" :aria-sort="ariaSort('update')">
            <SortButton :active="sortKey === 'update'" :desc="sortDesc" @click="sortBy('update')">Updates</SortButton>
          </TableHead>
          <TableHead :class="[hide.actions, 'w-40']"><span class="sr-only">Actions</span></TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <template v-for="s in rows" :key="key(s)">
          <TableRow class="cursor-pointer" :data-state="open === key(s) ? 'selected' : undefined" @click="toggle(s)">
            <TableCell>
              <button type="button" class="inline-flex items-center gap-1.5 text-left font-semibold" :aria-expanded="open === key(s)">
                <ChevronRight :class="['size-4 shrink-0 text-muted-foreground transition-transform', { 'rotate-90': open === key(s) }]" aria-hidden="true" />
                {{ s.name }}
              </button>
              <span class="block pl-5.5">
                <span v-if="s.job?.ended && !s.job.ok" :class="cn(sub, 'text-bad')">{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }} failed {{ ago(s.job.ended) }}</span>
                <span v-else-if="!s.managed" :class="sub">outside /opt/stacks</span>
                <span v-else-if="!s.file" :class="sub">no compose file yet</span>
                <span v-else-if="s.access?.some((a) => a.full)" :class="cn(sub, 'text-bad')">can take over the NAS</span>
                <StateBadge v-if="hasUpdate(s)" kind="info" class="mt-1 xl:hidden">{{ UPDATE_WORDS[stackUpdate(s)!] }}</StateBadge>
              </span>
            </TableCell>
            <TableCell>
              <StateBadge :kind="status(s).cls" :title="s.problems.join('\n') || main(s)?.status">{{ status(s).text }}</StateBadge>
              <span v-if="since(s)" :class="cn(sub, 'mt-0.5')" :title="since(s)!.title">{{ since(s)!.text }}</span>
            </TableCell>
            <TableCell :class="[hide.version, 'font-mono text-xs break-all']">{{ main(s)?.version || '–' }}</TableCell>
            <TableCell :class="hide.endpoint">
              <span class="flex flex-wrap gap-x-2.5">
                <template v-for="(l, i) in links(s.containers)" :key="l.href">
                  <a v-if="i < 2" :href="l.href" target="_blank" rel="noopener" :class="link" @click.stop>{{ l.text }}</a>
                </template>
                <span v-if="links(s.containers).length > 2" class="text-muted-foreground" :title="links(s.containers).slice(2).map((l) => l.text).join('\n')">
                  +{{ links(s.containers).length - 2 }}
                </span>
                <span v-if="!links(s.containers).length" class="text-muted-foreground">–</span>
              </span>
            </TableCell>
            <TableCell :class="[hide.usage, num]">
              <template v-if="memory(s.containers)">{{ bytes(memory(s.containers)) }}</template>
              <span v-else class="text-muted-foreground">–</span>
              <span v-if="s.containers.length === 1 && s.containers[0].memory_limit" :class="sub">of {{ bytes(s.containers[0].memory_limit) }}</span>
            </TableCell>
            <TableCell :class="[hide.usage, num]">
              <template v-if="cpu(s.containers) !== undefined">{{ percent(cpu(s.containers)!) }}</template>
              <span v-else class="text-muted-foreground">–</span>
            </TableCell>
            <TableCell :class="hide.update">
              <template v-if="stackUpdate(s)">
                <StateBadge v-if="hasUpdate(s)" kind="info" :title="updateTitle(stackUpdate(s)!, s.containers)">{{ UPDATE_WORDS[stackUpdate(s)!] }}</StateBadge>
                <span v-else :class="['text-xs', stackUpdate(s) === 'error' ? 'text-bad' : 'text-muted-foreground']" :title="updateTitle(stackUpdate(s)!, s.containers)">
                  {{ UPDATE_WORDS[stackUpdate(s)!] }}
                </span>
              </template>
              <span v-else class="text-muted-foreground">–</span>
            </TableCell>
            <TableCell :class="[hide.actions, 'text-right whitespace-nowrap']" @click.stop>
              <template v-if="s.managed && !jobRunning(s)">
                <Button v-if="s.state === 'running' || s.state === 'partial'" variant="ghost" size="icon-sm" title="Stop" aria-label="Stop" :disabled="busy === key(s)" @click="act(s, 'stop')">
                  <Square />
                </Button>
                <Button v-else variant="ghost" size="icon-sm" title="Start" aria-label="Start" :disabled="busy === key(s) || !s.file" @click="act(s, 'up')"><Play /></Button>
                <Button variant="ghost" size="icon-sm" title="Restart" aria-label="Restart" :disabled="busy === key(s) || s.state === 'down'" @click="act(s, 'restart')">
                  <RotateCw />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  :class="{ 'text-primary': hasUpdate(s) }"
                  title="Update: pull the images, then restart what changed"
                  aria-label="Update"
                  :disabled="busy === key(s) || !s.file"
                  @click="act(s, 'update')"
                >
                  <Download />
                </Button>
                <Button variant="ghost" size="sm" @click="edit(s)">Edit</Button>
              </template>
            </TableCell>
          </TableRow>

          <template v-if="open === key(s)">
            <TableRow v-for="c in s.containers" :key="c.name" class="bg-muted/30 text-sm">
              <TableCell class="pl-10!">
                <span class="font-mono">{{ c.service || c.name }}</span>
                <span :class="cn(sub, 'font-mono break-all')" :title="c.image">{{ shortImage(c.image) }}<template v-if="c.image.includes('@sha256:')">, pinned to a digest</template></span>
              </TableCell>
              <TableCell
                :class="['text-xs', { 'text-bad': c.state === 'restarting' || c.health === 'unhealthy' }]"
                :title="c.state === 'running' && c.started ? `Started ${moment(c.started)}` : c.finished ? `Stopped ${moment(c.finished)}` : undefined"
              >
                {{ c.status }}
              </TableCell>
              <TableCell :class="[hide.version, 'font-mono text-xs break-all']">{{ c.version || '–' }}</TableCell>
              <TableCell :class="hide.endpoint">
                <span class="flex flex-wrap gap-x-2.5">
                  <a v-for="l in links([c])" :key="l.href" :href="l.href" target="_blank" rel="noopener" :class="link">{{ l.text }}</a>
                </span>
              </TableCell>
              <TableCell :class="[hide.usage, num]">
                <template v-if="c.memory">{{ bytes(c.memory) }}</template>
                <span v-if="c.memory_limit" :class="sub">of {{ bytes(c.memory_limit) }}</span>
              </TableCell>
              <TableCell :class="[hide.usage, num]">{{ c.cpu !== undefined ? percent(c.cpu) : '' }}</TableCell>
              <TableCell
                :class="[hide.update, 'text-xs', c.update === 'available' || c.update === 'restart' ? 'text-primary' : c.update === 'error' ? 'text-bad' : 'text-muted-foreground']"
                :title="updateTitle(c.update, [c])"
              >
                {{ UPDATE_WORDS[c.update] }}
              </TableCell>
              <TableCell :class="hide.actions" />
            </TableRow>

            <TableRow class="hover:bg-transparent">
              <TableCell colspan="8" class="bg-muted/30 p-4!">
                <div class="grid gap-3">
                  <!-- A narrower screen: what the hidden columns show, and the buttons. -->
                  <div class="grid gap-3 xl:hidden">
                    <div v-if="s.managed && !jobRunning(s)" class="flex flex-wrap gap-2 lg:hidden">
                      <Button v-if="s.state === 'running' || s.state === 'partial'" variant="outline" size="sm" :disabled="busy === key(s)" @click="act(s, 'stop')"><Square />Stop</Button>
                      <Button v-else variant="outline" size="sm" :disabled="busy === key(s) || !s.file" @click="act(s, 'up')"><Play />Start</Button>
                      <Button variant="outline" size="sm" :disabled="busy === key(s) || s.state === 'down'" @click="act(s, 'restart')"><RotateCw />Restart</Button>
                      <Button :variant="hasUpdate(s) ? 'default' : 'outline'" size="sm" :disabled="busy === key(s) || !s.file" @click="act(s, 'update')"><Download />Update</Button>
                    </div>
                    <dl class="grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1.5 text-sm">
                      <template v-if="links(s.containers).length">
                        <dt class="text-muted-foreground xl:hidden">Endpoint</dt>
                        <dd class="flex flex-wrap gap-x-2.5 xl:hidden">
                          <a v-for="l in links(s.containers)" :key="l.href" :href="l.href" target="_blank" rel="noopener" :class="link">{{ l.text }}</a>
                        </dd>
                      </template>
                      <dt class="text-muted-foreground xl:hidden">Version</dt>
                      <dd class="font-mono text-xs break-all xl:hidden">{{ main(s)?.version || '–' }}</dd>
                      <template v-if="memory(s.containers)">
                        <dt class="text-muted-foreground sm:hidden">Memory</dt>
                        <dd class="tabular-nums sm:hidden">
                          {{ bytes(memory(s.containers)) }}<template v-if="cpu(s.containers) !== undefined">, CPU {{ percent(cpu(s.containers)!) }}</template>
                        </dd>
                      </template>
                      <template v-if="stackUpdate(s)">
                        <dt class="text-muted-foreground xl:hidden">Updates</dt>
                        <dd :class="['xl:hidden', { 'text-bad': stackUpdate(s) === 'error' }]">{{ updateTitle(stackUpdate(s)!, s.containers) }}</dd>
                      </template>
                    </dl>
                  </div>

                  <Notice v-if="s.problems.length" kind="warn">
                    <ul class="list-disc space-y-1 pl-4">
                      <li v-for="p in s.problems" :key="p">{{ p }}</li>
                    </ul>
                  </Notice>
                  <Notice
                    v-if="s.access?.length"
                    :kind="s.access.some((a) => a.full) ? 'bad' : 'warn'"
                    :title="s.access.some((a) => a.full) ? 'This app can take over the NAS: its compose file gives it what root has.' : 'This app reaches beyond its own containers.'"
                  >
                    <ul class="list-disc space-y-1 pl-4">
                      <li v-for="a in s.access" :key="a.service + a.what">{{ a.service }} {{ a.what }}</li>
                    </ul>
                  </Notice>

                  <template v-if="s.job">
                    <details v-if="s.job.ended" class="group grid gap-2" :open="!s.job.ok">
                      <summary :class="['cursor-pointer text-sm font-medium', { 'text-bad': !s.job.ok }]">
                        <template v-if="s.job.ok">{{ JOB_WORDS[s.job.action]?.[1] ?? s.job.action }} {{ ago(s.job.ended) }}.</template>
                        <template v-else>{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }} failed {{ ago(s.job.ended) }}.</template>
                      </summary>
                      <LogView class="mt-2">{{ s.job.output }}</LogView>
                    </details>
                    <div v-else class="grid gap-2">
                      <p class="text-sm font-medium">{{ JOB_WORDS[s.job.action]?.[0] ?? s.job.action }}…</p>
                      <LogView>{{ s.job.output }}</LogView>
                    </div>
                  </template>

                  <p v-if="!s.managed" class="text-muted-foreground">
                    Runs from <span class="font-mono">{{ s.dir }}</span>, outside /opt/stacks: byonas shows it but leaves it alone.
                  </p>

                  <template v-else>
                    <div class="flex flex-wrap items-center gap-2">
                      <template v-if="s.containers.length">
                        <strong class="text-sm">Logs</strong>
                        <NativeSelect v-model.number="logs.lines" size="sm" aria-label="Lines" @change="loadLogs">
                          <option :value="100">last 100 lines</option>
                          <option :value="300">last 300 lines</option>
                          <option :value="1000">last 1000 lines</option>
                        </NativeSelect>
                        <Button variant="outline" size="sm" :disabled="logs.loading" @click="loadLogs"><RotateCw />Refresh</Button>
                      </template>
                      <Button variant="outline" size="sm" @click="edit(s)">Edit the compose file</Button>
                      <Button
                        v-if="s.state === 'stopped'"
                        variant="destructive"
                        size="sm"
                        class="ml-auto"
                        :disabled="busy === key(s) || jobRunning(s)"
                        @click="act(s, 'down')"
                      >
                        Remove containers
                      </Button>
                    </div>

                    <Notice v-if="detailError" kind="bad"><pre class="font-mono text-xs whitespace-pre-wrap">{{ detailError }}</pre></Notice>

                    <LogView v-if="s.containers.length">{{ logs.output || (logs.loading ? 'Reading…' : '') }}</LogView>
                    <p v-else class="text-muted-foreground">No containers yet: start the app, or edit its compose file first.</p>
                  </template>
                </div>
              </TableCell>
            </TableRow>
          </template>
        </template>

        <TableRow v-if="!rows.length" class="hover:bg-transparent">
          <TableCell colspan="8" class="py-8 text-center text-muted-foreground">
            No apps match.
            <Button variant="ghost" size="sm" @click="(filter = 'all'), (query = '')">Show all</Button>
          </TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <p v-else-if="stacks" class="p-8 text-center text-muted-foreground">No apps yet. A folder in /opt/stacks with a compose.yaml is an app.</p>
    <p v-else-if="!error" class="p-8 text-center text-muted-foreground">Reading the apps…</p>
  </Card>

  <ImageWizard
    v-if="wizard"
    :used-ports="usedPorts()"
    @close="wizard = false"
    @pick="fromImage"
    @blank="(wizard = false), edit(null)"
    @unauthorized="emit('unauthorized')"
  />
  <ComposeDialog
    v-if="editing"
    :name="editing.name || undefined"
    :dir="editing.dir"
    :running="editing.running"
    :template="editing.template ?? NEW_APP"
    :initial-name="editing.initialName"
    :info="editing.info"
    :used-ports="usedPorts(editing.name)"
    :folders="folders"
    @close="editing = null"
    @saved="onSaved"
    @apply="applyNow"
    @unauthorized="emit('unauthorized')"
  />
</template>
