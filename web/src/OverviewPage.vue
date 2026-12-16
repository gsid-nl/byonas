<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getHardwareHistory, getOverview, Unauthorized, type DiskLoad, type Gpu, type HardwareHistory, type Overview, type RaidArray } from './api'
import { CircleCheck, CircleX, RefreshCw, TriangleAlert, X } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import MeterBar from './components/MeterBar.vue'
import PageHead from './components/PageHead.vue'
import Segmented from './components/Segmented.vue'
import StateBadge from './components/StateBadge.vue'
import { bytes, clock, rate, uptime } from './format'
import TimeChart, { type Series } from './TimeChart.vue'
import UsageBar from './UsageBar.vue'
import { fromOverview, hide, hideAll, hiddenCount, showAll, shownNotes } from './notes'
import { useLive } from './live'

// The first screen answers one question: is my data safe? Everything else on
// it is there to back up that answer. ZFS is recommended, not required: on a
// machine without it the same screen covers mdadm arrays and filesystems.

const emit = defineEmits<{ unauthorized: [] }>()

const overview = ref<Overview | null>(null)
const error = ref('')
const loadedAt = ref<Date | null>(null)

let inflight: AbortController | undefined

async function load() {
  inflight?.abort()
  inflight = new AbortController()
  try {
    overview.value = await getOverview(inflight.signal)
    error.value = ''
    loadedAt.value = new Date()
    fromOverview(overview.value)
  } catch (e) {
    if ((e as Error).name === 'AbortError') return
    if (e instanceof Unauthorized) {
      emit('unauthorized')
      return
    }
    error.value = (e as Error).message
  }
}
useLive(load, 10_000)

function disks(a: RaidArray): string {
  if (!a.disks) return '' // raid0 and linear report no member count
  let s = `${a.working} of ${a.disks}`
  if (a.sync) s += `, ${a.sync} ${a.progress?.toFixed(1)}%`
  return s
}

// The charts: one range for all of them, set in the row above.
const range = ref<'hour' | 'day'>('hour')
const history = ref<HardwareHistory | null>(null)
const histLoading = ref(false)
let histFlight: AbortController | undefined
async function loadHistory() {
  histFlight?.abort()
  const flight = (histFlight = new AbortController())
  try {
    history.value = await getHardwareHistory(range.value, flight.signal)
  } catch (e) {
    if ((e as Error).name === 'AbortError') return
    if (e instanceof Unauthorized) emit('unauthorized')
    // Without history the cards still show the current values.
  } finally {
    if (histFlight === flight) histLoading.value = false
  }
}
// The hour moves with every sample (5 s), the day with every minute.
useLive(loadHistory, () => (range.value === 'hour' ? 5_000 : 60_000))
watch(range, () => {
  histLoading.value = true
  loadHistory()
})

const pct = (v: number) => `${Math.round(v)}%`
const deg = (v: number) => `${Math.round(v)} °C`

const cpuSeries = computed<Series[]>(() => [{ name: 'Busy', color: 'var(--series-1)', values: history.value?.cpu ?? [] }])
const tempSeries = computed<Series[]>(() => [{ name: 'Temperature', color: 'var(--series-1)', values: history.value?.temp ?? [] }])
const gpuSeries = computed<Series[]>(() =>
  (history.value?.gpus ?? []).map((g, i) => ({ name: g.name, color: `var(--series-${Math.min(i + 1, 3)})`, values: g.busy })),
)
const diskSeries = computed<Series[]>(() => {
  const d = history.value?.disks
  if (!d) return []
  const list: Series[] = [{ name: 'Busiest disk', color: 'var(--series-1)', values: d.busiest }]
  if (d.waiting) list.push({ name: 'Programs waiting', color: 'var(--series-2)', values: d.waiting })
  return list
})
const trafficSeries = computed<Series[]>(() => {
  const d = history.value?.disks
  if (!d) return []
  return [
    { name: 'Read', color: 'var(--series-1)', values: d.read },
    { name: 'Written', color: 'var(--series-2)', values: d.write },
  ]
})
// The disks now: the busiest one, and what all of them do together.
const disksNow = computed(() => {
  const a = overview.value?.hardware?.disks
  if (!a?.disks.length) return null
  const sum = (f: (d: DiskLoad) => number) => a.disks.reduce((n, d) => n + f(d), 0)
  return {
    busiest: a.disks.reduce((m, d) => (d.busy > m.busy ? d : m)),
    read: sum((d) => d.read),
    write: sum((d) => d.write),
    waiting: a.waiting,
  }
})
// Each part keeps its colour, also when there is no ZFS cache.
const memSeries = computed<Series[]>(() => {
  const h = history.value
  if (!h) return []
  const list: Series[] = [{ name: 'Apps and system', color: 'var(--series-1)', values: h.apps }]
  if (h.zfs.some((v) => v > 0)) list.push({ name: 'ZFS cache', color: 'var(--series-2)', values: h.zfs })
  list.push({ name: 'File cache', color: 'var(--series-3)', values: h.cache })
  return list
})

const mem = computed(() => overview.value?.hardware?.memory)
const memParts = computed(() => {
  const m = mem.value
  if (!m) return []
  const parts = [{ key: 'apps', name: 'Apps and system', note: 'programs, containers and the kernel', value: m.apps, color: 'var(--series-1)' }]
  if (m.zfs > 0 || m.zfs_max) {
    let note = 'gives memory back when apps need it'
    if (m.zfs_max) note += `; may grow to ${bytes(m.zfs_max)}`
    if (m.zfs_hits !== undefined) note += `; ${m.zfs_hits}% of reads come from it`
    parts.push({ key: 'zfs', name: 'ZFS cache', note, value: m.zfs, color: 'var(--series-2)' })
  }
  parts.push({ key: 'cache', name: 'File cache', note: 'recently read files, dropped as soon as memory is needed', value: m.cache, color: 'var(--series-3)' })
  parts.push({ key: 'free', name: 'Free', note: '', value: m.free, color: 'var(--border-strong)' })
  return parts
})
const board = computed(() => overview.value?.hardware?.board)

// "Gigabyte Technology Co., Ltd." is Gigabyte.
const shortVendor = (v = '') => v.replace(/,?\s+(technology|computer|co\.|ltd\.?|inc\.?|corporation|corp\.?|international|gmbh|llc\.?)\b.*$/i, '')
const boardName = computed(() => {
  const b = board.value
  if (!b?.name) return ''
  const vendor = shortVendor(b.vendor)
  const model = b.product || b.name
  return model.toLowerCase().startsWith(vendor.toLowerCase()) ? model : `${vendor} ${model}`.trim()
})

// 2 × 16 GiB DDR4 at 2133 MT/s, 2 of 2 slots used, up to 64 GiB.
const moduleSummary = computed(() => {
  const b = board.value
  const ms = b?.modules ?? []
  if (!ms.length) return ''
  const same = (f: (m: (typeof ms)[number]) => unknown) => ms.every((m) => f(m) === f(ms[0]))
  let what = same((m) => m.size) ? `${ms.length} × ${bytes(ms[0].size)}` : ms.map((m) => bytes(m.size)).join(' + ')
  if (same((m) => m.type) && ms[0].type) what += ` ${ms[0].type}`
  if (same((m) => m.speed) && ms[0].speed) what += ` at ${ms[0].speed} MT/s`
  const slots = b?.slots ? `, ${ms.length} of ${b.slots} slots used` : ''
  const most = b?.max_memory ? `, the board takes up to ${bytes(b.max_memory)}` : ''
  return `${what}${slots}${most}.`
})

const share = (v: number) => (mem.value?.total ? `${Math.round((v / mem.value.total) * 100)}%` : '')

const ghz = (mhz: number) => `${(mhz / 1000).toFixed(1)} GHz`

// Warm is fine; near the limit the processor slows itself down.
function heat(t: number, high = 90): string {
  if (t >= high - 5) return 'text-bad'
  if (t >= high - 15) return 'text-warn'
  return ''
}

function gpuSub(g: Gpu): string {
  const parts = [g.driver || 'no driver', g.slot]
  if (g.virtual) parts.unshift('virtual')
  return parts.filter(Boolean).join(', ')
}

onBeforeUnmount(() => {
  inflight?.abort()
  histFlight?.abort()
})

const RANGES: { value: typeof range.value; label: string }[] = [
  { value: 'hour', label: 'Last hour' },
  { value: 'day', label: 'Last 24 hours' },
]

// Classes used more than once below.
const sub = 'block text-xs font-normal text-muted-foreground'
const grid = 'grid items-start gap-6 grid-cols-[repeat(auto-fit,minmax(min(100%,32rem),1fr))]'
const hwGrid = 'grid items-start gap-6 grid-cols-[repeat(auto-fit,minmax(min(100%,22rem),1fr))]'
const head = 'border-b'
const title = 'font-semibold'
const factRow = 'grid grid-cols-[7rem_1fr] gap-4'
</script>

<template>
  <PageHead title="Overview">
    <!-- All well takes one line; only what needs attention gets the big block below. -->
    <p v-if="overview?.safe && !error" class="flex items-center gap-1.5 font-medium text-ok">
      <CircleCheck class="size-5 shrink-0" aria-hidden="true" />
      {{ overview.notes.length ? 'Your data is safe: nothing needs attention.' : 'Your data is safe: all storage is healthy and has room to spare.' }}
    </p>
    <template #actions>
      <span v-if="loadedAt" class="text-sm text-muted-foreground">Updated {{ clock(loadedAt) }}</span>
      <Button variant="outline" size="lg" @click="load"><RefreshCw />Refresh</Button>
    </template>
  </PageHead>

  <section v-if="error" class="flex gap-4 rounded-xl border border-bad/40 bg-bad-bg p-5" role="alert">
    <CircleX class="size-7 shrink-0 text-bad" aria-hidden="true" />
    <div class="grid gap-1">
      <h2 class="text-lg font-bold text-bad">Cannot read the state of this NAS</h2>
      <p>{{ error }}</p>
    </div>
  </section>

  <template v-if="overview">
    <section v-if="!error && !overview.safe" class="flex gap-4 rounded-xl border border-warn/40 bg-warn-bg p-5" role="alert">
      <TriangleAlert class="size-7 shrink-0 text-warn" aria-hidden="true" />
      <div class="grid gap-2">
        <h2 class="text-xl font-bold text-warn">Your data needs attention.</h2>
        <ul class="list-disc space-y-1 pl-5">
          <li v-for="item in overview.attention" :key="item">{{ item }}</li>
        </ul>
      </div>
    </section>

    <dl class="grid grid-cols-[repeat(auto-fill,minmax(min(100%,13rem),1fr))] gap-3">
      <div class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Host</dt>
        <dd class="mt-0.5 font-semibold break-words">{{ overview.system.fqdn || overview.system.hostname }}</dd>
      </div>
      <div v-if="overview.system.debian || overview.system.kernel" class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">System</dt>
        <dd class="mt-0.5 font-semibold break-words">
          <template v-if="overview.system.debian">Debian {{ overview.system.debian }}</template>
          <span v-if="overview.system.kernel" class="text-sm font-normal text-muted-foreground"
            ><template v-if="overview.system.debian"> · </template>kernel {{ overview.system.kernel }}</span
          >
        </dd>
      </div>
      <div v-if="boardName" class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Board</dt>
        <dd class="mt-0.5 font-semibold break-words">
          {{ boardName }}<span v-if="board?.product" class="text-sm font-normal text-muted-foreground"> (board {{ board.name }})</span>
          <span v-if="board?.bios" class="text-sm font-normal text-muted-foreground"> · BIOS {{ board.bios }}</span>
        </dd>
      </div>
      <div v-if="board?.asset_tag" class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Asset tag</dt>
        <dd class="mt-0.5 font-semibold break-words">{{ board.asset_tag }}</dd>
      </div>
      <div v-if="overview.apps" class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Apps</dt>
        <dd class="mt-0.5 font-semibold">{{ overview.apps.running }} of {{ overview.apps.total }} running</dd>
      </div>
      <div class="rounded-xl border bg-card px-4 py-3">
        <dt class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">Up</dt>
        <dd class="mt-0.5 font-semibold">{{ uptime(overview.system.uptime_seconds) }}</dd>
      </div>
    </dl>

    <div v-if="overview.hardware" class="flex flex-wrap items-center gap-2">
      <span id="chart-range" class="text-sm text-muted-foreground">Charts show</span>
      <Segmented v-model="range" aria-labelledby="chart-range" :options="RANGES" />
    </div>

    <div :class="grid">
      <Card v-if="overview.pools.length">
        <CardHeader :class="head"><CardTitle :class="title">ZFS pools</CardTitle></CardHeader>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Pool</TableHead>
              <TableHead class="w-28">Health</TableHead>
              <TableHead class="w-1/2">Used</TableHead>
              <TableHead class="w-24 text-right max-sm:hidden">Free</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="pool in overview.pools" :key="pool.name">
              <TableCell class="font-semibold">{{ pool.name }}</TableCell>
              <TableCell><StateBadge :kind="pool.health === 'ONLINE' ? 'ok' : 'bad'">{{ pool.health }}</StateBadge></TableCell>
              <TableCell>
                <UsageBar :label="pool.name" :percent="pool.used_percent" :size="pool.size" />
                <span class="text-xs text-muted-foreground sm:hidden">{{ bytes(pool.free) }} free</span>
              </TableCell>
              <TableCell class="text-right whitespace-nowrap tabular-nums max-sm:hidden">{{ bytes(pool.free) }}</TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </Card>

      <Card v-if="overview.arrays.length">
        <CardHeader :class="head"><CardTitle :class="title">RAID arrays</CardTitle></CardHeader>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead class="w-32">Array</TableHead>
              <TableHead class="w-24">Level</TableHead>
              <TableHead class="w-28">State</TableHead>
              <TableHead>Disks</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="a in overview.arrays" :key="a.name">
              <TableCell class="font-mono font-semibold">{{ a.name }}</TableCell>
              <TableCell>{{ a.level || 'unknown' }}</TableCell>
              <TableCell><StateBadge :kind="a.state === 'ok' && !a.failed ? 'ok' : 'bad'">{{ a.state }}</StateBadge></TableCell>
              <TableCell>{{ disks(a) }}</TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </Card>

      <Card v-if="overview.filesystems.length">
        <CardHeader :class="head"><CardTitle :class="title">Filesystems</CardTitle></CardHeader>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Mounted on</TableHead>
              <TableHead class="w-1/2">Used</TableHead>
              <TableHead class="w-24 text-right max-sm:hidden">Free</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="fs in overview.filesystems" :key="fs.mount">
              <TableCell>
                <span class="font-mono font-semibold">{{ fs.mount }}</span>
                <span :class="sub">{{ fs.type }} on {{ fs.device }}</span>
              </TableCell>
              <TableCell>
                <UsageBar :label="fs.mount" :percent="fs.used_percent" :size="fs.size" />
                <span class="text-xs text-muted-foreground sm:hidden">{{ bytes(fs.free) }} free</span>
              </TableCell>
              <TableCell class="text-right whitespace-nowrap tabular-nums max-sm:hidden">{{ bytes(fs.free) }}</TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </Card>
    </div>

    <div :class="hwGrid">
      <Card v-if="overview.hardware">
        <CardHeader :class="head"><CardTitle :class="title">Processor</CardTitle></CardHeader>
        <CardContent class="grid grid-cols-1 gap-4">
          <p class="font-semibold">
            {{ overview.hardware.cpu.model || 'Unknown processor' }}
            <span :class="sub">{{ overview.hardware.cpu.cores }} cores, {{ overview.hardware.cpu.threads }} threads</span>
          </p>
          <MeterBar v-if="overview.hardware.cpu.usage !== undefined" :value="overview.hardware.cpu.usage" label="Processor busy">
            {{ Math.round(overview.hardware.cpu.usage) }}% busy over the last seconds
          </MeterBar>
          <dl class="grid gap-2">
            <div :class="factRow">
              <dt class="text-muted-foreground">Load</dt>
              <dd :class="['tabular-nums', { 'text-warn': overview.hardware.cpu.load[0] > overview.hardware.cpu.threads }]">
                {{ overview.hardware.cpu.load.map((l) => l.toFixed(2)).join(' · ') }}
                <span class="text-sm text-muted-foreground">1, 5, 15 minutes; {{ overview.hardware.cpu.threads }} is fully busy</span>
              </dd>
            </div>
            <div v-if="overview.hardware.cpu.temp !== undefined" :class="factRow">
              <dt class="text-muted-foreground">Temperature</dt>
              <dd :class="['tabular-nums', heat(overview.hardware.cpu.temp, overview.hardware.cpu.high)]" :title="overview.hardware.cpu.sensor">
                {{ Math.round(overview.hardware.cpu.temp) }} °C
                <span v-if="overview.hardware.cpu.high" class="text-sm text-muted-foreground">limit {{ overview.hardware.cpu.high }} °C</span>
              </dd>
            </div>
            <div v-if="overview.hardware.cpu.mhz" :class="factRow">
              <dt class="text-muted-foreground">Clock</dt>
              <dd class="tabular-nums">
                {{ ghz(overview.hardware.cpu.mhz) }}
                <span v-if="overview.hardware.cpu.max_mhz" class="text-sm text-muted-foreground">up to {{ ghz(overview.hardware.cpu.max_mhz) }}</span>
              </dd>
            </div>
          </dl>
          <div v-if="history" :class="['grid gap-4 transition-opacity', { 'opacity-60': histLoading }]">
            <TimeChart label="Busy" :times="history.times" :series="cpuSeries" :format="pct" :max="100" />
            <TimeChart v-if="history.temp" label="Temperature" :times="history.times" :series="tempSeries" :format="deg" />
          </div>
          <p v-if="!overview.hardware.gpus.length" class="text-sm text-muted-foreground">
            No graphics chip found: apps that convert video, such as Jellyfin, do it on the processor.
          </p>
        </CardContent>
      </Card>

      <Card v-if="disksNow">
        <CardHeader :class="head">
          <CardTitle :class="title">Disk activity</CardTitle>
          <CardAction><a href="#disks" class="text-sm text-primary underline">Per disk</a></CardAction>
        </CardHeader>
        <CardContent class="grid grid-cols-1 gap-4">
          <MeterBar :value="disksNow.busiest.busy" label="Busiest disk">
            <span class="font-mono">{{ disksNow.busiest.name }}</span>, the busiest disk, had work {{ Math.round(disksNow.busiest.busy) }}% of the last seconds
          </MeterBar>
          <dl class="grid gap-2">
            <div :class="factRow">
              <dt class="text-muted-foreground">Read</dt>
              <dd class="tabular-nums">{{ rate(disksNow.read) }} <span class="text-sm text-muted-foreground">all disks together</span></dd>
            </div>
            <div :class="factRow">
              <dt class="text-muted-foreground">Written</dt>
              <dd class="tabular-nums">{{ rate(disksNow.write) }}</dd>
            </div>
            <div v-if="disksNow.waiting !== undefined" :class="factRow">
              <dt class="text-muted-foreground">Waiting</dt>
              <dd class="tabular-nums">
                {{ Math.round(disksNow.waiting) }}%
                <span class="text-sm text-muted-foreground">of the time a program waited for a disk; a quiet processor does not show this</span>
              </dd>
            </div>
          </dl>
          <div v-if="history?.disks" :class="['grid gap-4 transition-opacity', { 'opacity-60': histLoading }]">
            <TimeChart label="Busy" :times="history.times" :series="diskSeries" :format="pct" :max="100" legend />
            <TimeChart label="Read and written" :times="history.times" :series="trafficSeries" :format="rate" legend />
          </div>
        </CardContent>
      </Card>

      <Card v-if="overview.hardware?.gpus.length">
        <CardHeader :class="head"><CardTitle :class="title">Graphics</CardTitle></CardHeader>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Chip</TableHead>
              <TableHead class="w-2/5">Busy</TableHead>
              <TableHead class="w-24 text-right max-sm:hidden">Memory</TableHead>
              <TableHead class="w-28 text-right max-sm:hidden">Temperature</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="g in overview.hardware.gpus" :key="g.slot">
              <TableCell class="min-w-36 font-semibold">
                {{ g.name }}
                <span :class="sub">{{ gpuSub(g) }}</span>
                <span v-if="g.render" :class="sub">For apps: <span class="font-mono">{{ g.render }}</span></span>
              </TableCell>
              <TableCell>
                <MeterBar v-if="g.usage !== undefined" :value="g.usage" :label="`${g.name} busy`" :full="101">
                  {{ Math.round(g.usage) }}%<template v-if="g.power !== undefined">, {{ Math.round(g.power) }} W</template>
                </MeterBar>
                <span v-else-if="g.mhz" class="text-sm">{{ g.mhz }} MHz<span v-if="g.max_mhz" class="text-muted-foreground"> of {{ g.max_mhz }}</span></span>
                <span v-else class="text-muted-foreground">–</span>
              </TableCell>
              <TableCell class="text-right whitespace-nowrap tabular-nums max-sm:hidden">
                <template v-if="g.mem_total">{{ bytes(g.mem_used ?? 0) }} <span class="text-sm text-muted-foreground">of {{ bytes(g.mem_total) }}</span></template>
                <span v-else class="text-muted-foreground">–</span>
              </TableCell>
              <TableCell class="text-right whitespace-nowrap tabular-nums max-sm:hidden">
                <span v-if="g.temp !== undefined" :class="heat(g.temp)">{{ Math.round(g.temp) }} °C</span>
                <span v-else class="text-muted-foreground">–</span>
              </TableCell>
            </TableRow>
          </TableBody>
        </Table>
        <CardContent class="grid gap-4">
          <div v-if="history?.gpus.length" class="transition-opacity" :class="{ 'opacity-60': histLoading }">
            <TimeChart label="Busy" :times="history.times" :series="gpuSeries" :format="pct" :max="100" legend />
          </div>
          <p class="text-sm text-muted-foreground">
            <template v-if="overview.hardware.gpus.some((g) => g.render)">
              Apps such as Jellyfin use a chip through the device after "For apps", to convert video in hardware.
            </template>
            Drivers, firmware and what each chip converts are under
            <a href="#system/graphics" class="text-primary underline">System, Graphics</a>.
          </p>
        </CardContent>
      </Card>

      <Card v-if="mem?.total">
        <CardHeader :class="head"><CardTitle :class="title">Memory</CardTitle></CardHeader>
        <CardContent class="grid grid-cols-1 gap-4">
          <p class="font-semibold">
            {{ bytes(mem.total) }}
            <span :class="sub">{{ bytes(mem.available + mem.zfs) }} free to use: free memory plus the caches the system gives back</span>
          </p>
          <div class="flex h-2.5 gap-0.5 overflow-hidden rounded-full" role="img" :aria-label="memParts.map((p) => `${p.name} ${bytes(p.value)}`).join(', ')">
            <span v-for="p in memParts.filter((q) => q.value > 0)" :key="p.key" :style="{ flex: `${p.value} 0 0`, background: p.color }" />
          </div>
          <ul class="grid gap-2 text-sm">
            <li v-for="p in memParts" :key="p.key" class="grid grid-cols-[0.75rem_1fr_auto_2.5rem] items-baseline gap-x-3">
              <span class="size-2.5 rounded-sm" :style="{ background: p.color }" />
              <span class="font-medium">{{ p.name }}<span v-if="p.note" :class="sub">{{ p.note }}</span></span>
              <span class="text-right whitespace-nowrap tabular-nums">{{ bytes(p.value) }}</span>
              <span class="text-right text-muted-foreground tabular-nums">{{ share(p.value) }}</span>
            </li>
          </ul>
          <template v-if="board?.modules.length">
            <p class="text-sm">{{ moduleSummary }}</p>
            <div class="-mx-4">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Slot</TableHead>
                    <TableHead class="text-right">Size</TableHead>
                    <TableHead class="max-sm:hidden">Type</TableHead>
                    <TableHead class="text-right">Speed</TableHead>
                    <TableHead>Module</TableHead>
                    <TableHead class="text-right max-sm:hidden">Rank</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  <TableRow v-for="m in board.modules" :key="m.slot">
                    <TableCell class="font-mono text-xs font-semibold whitespace-nowrap">{{ m.slot }}</TableCell>
                    <TableCell class="text-right whitespace-nowrap tabular-nums">{{ bytes(m.size) }}</TableCell>
                    <TableCell class="max-sm:hidden">{{ [m.type, m.form].filter(Boolean).join(' ') || '–' }}</TableCell>
                    <TableCell
                      class="text-right whitespace-nowrap tabular-nums"
                      :title="m.max_speed && m.max_speed !== m.speed ? `The module reports ${m.max_speed} MT/s` : undefined"
                    >
                      {{ m.speed ? `${m.speed} MT/s` : '–' }}
                    </TableCell>
                    <TableCell>{{ [m.manufacturer, m.part].filter(Boolean).join(' ') || '–' }}</TableCell>
                    <TableCell class="text-right tabular-nums max-sm:hidden">{{ m.rank || '–' }}</TableCell>
                  </TableRow>
                </TableBody>
              </Table>
            </div>
          </template>
          <p v-if="mem.swap_total" class="text-sm">
            Swap {{ bytes(mem.swap_used) }} of {{ bytes(mem.swap_total) }} in use
            <span class="text-muted-foreground">: memory moved to disk when it runs short; a lot in use slows everything down.</span>
          </p>
          <div v-if="history" class="transition-opacity" :class="{ 'opacity-60': histLoading }">
            <TimeChart label="Memory in use" :times="history.times" :series="memSeries" :format="bytes" :max="history.total" stacked />
          </div>
        </CardContent>
      </Card>
    </div>

    <Card v-if="!error && shownNotes.length">
      <CardHeader :class="head">
        <CardTitle :class="title">Good to know</CardTitle>
        <CardAction class="flex items-center gap-1">
          <Button v-if="hiddenCount" variant="ghost" size="sm" @click="showAll">Show {{ hiddenCount }} hidden</Button>
          <Button variant="ghost" size="icon-sm" title="Hide all" aria-label="Hide all notes" @click="hideAll"><X /></Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <ul class="divide-y">
          <li v-for="note in shownNotes" :key="note" class="flex items-start justify-between gap-3 py-2 text-sm">
            <span class="pt-1">{{ note }}</span>
            <Button variant="ghost" size="icon-sm" title="Hide" :aria-label="`Hide: ${note}`" @click="hide(note)"><X /></Button>
          </li>
        </ul>
      </CardContent>
    </Card>
  </template>

  <p v-else-if="!error" class="text-muted-foreground">Reading the state of this NAS…</p>
</template>
