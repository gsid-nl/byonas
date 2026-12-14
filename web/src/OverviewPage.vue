<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getHardwareHistory, getOverview, Unauthorized, type Gpu, type HardwareHistory, type Overview, type RaidArray } from './api'
import { bytes, clock, uptime } from './format'
import Icon from './Icon.vue'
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
  if (t >= high - 5) return 'bad-text'
  if (t >= high - 15) return 'warn-text'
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
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Overview</h1>
      <!-- All well takes one line; only what needs attention gets the big block below. -->
      <p v-if="overview?.safe && !error" class="status-line">
        <Icon name="check" class="status-line__icon" />
        {{ overview.notes.length ? 'Your data is safe: nothing needs attention.' : 'Your data is safe: all storage is healthy and has room to spare.' }}
      </p>
    </div>
    <div class="actions">
      <span v-if="loadedAt" class="muted small">Updated {{ clock(loadedAt) }}</span>
      <button type="button" @click="load"><Icon name="refresh" />Refresh</button>
    </div>
  </header>

  <section v-if="error" class="status status--bad" role="alert">
    <Icon name="cross" class="status__icon" />
    <div>
      <h2>Cannot read the state of this NAS</h2>
      <p>{{ error }}</p>
    </div>
  </section>

  <template v-if="overview">
    <template v-if="!error">
      <section v-if="!overview.safe" class="status status--warn" role="alert">
        <Icon name="alert" class="status__icon" />
        <div>
          <h2>Your data needs attention.</h2>
          <ul>
            <li v-for="item in overview.attention" :key="item">{{ item }}</li>
          </ul>
        </div>
      </section>
    </template>

    <dl class="facts">
      <div class="fact">
        <dt>Host</dt>
        <dd>{{ overview.system.fqdn || overview.system.hostname }}</dd>
      </div>
      <div v-if="overview.system.debian || overview.system.kernel" class="fact">
        <dt>System</dt>
        <dd>
          <template v-if="overview.system.debian">Debian {{ overview.system.debian }}</template>
          <span v-if="overview.system.kernel" class="muted small"><template v-if="overview.system.debian"> · </template>kernel {{ overview.system.kernel }}</span>
        </dd>
      </div>
      <div v-if="boardName" class="fact">
        <dt>Board</dt>
        <dd>
          {{ boardName }}<span v-if="board?.product" class="muted small"> (board {{ board.name }})</span>
          <span v-if="board?.bios" class="muted small"> · BIOS {{ board.bios }}</span>
        </dd>
      </div>
      <div v-if="board?.asset_tag" class="fact">
        <dt>Asset tag</dt>
        <dd>{{ board.asset_tag }}</dd>
      </div>
      <div v-if="overview.apps" class="fact">
        <dt>Apps</dt>
        <dd>{{ overview.apps.running }} of {{ overview.apps.total }} running</dd>
      </div>
      <div class="fact">
        <dt>Up</dt>
        <dd>{{ uptime(overview.system.uptime_seconds) }}</dd>
      </div>
    </dl>

    <div v-if="overview.hardware" class="chart-range" role="group" aria-label="Time the charts show">
      <span class="muted small">Charts show</span>
      <button type="button" class="compact" :aria-pressed="range === 'hour'" @click="range = 'hour'">Last hour</button>
      <button type="button" class="compact" :aria-pressed="range === 'day'" @click="range = 'day'">Last 24 hours</button>
    </div>

    <div class="grid">
      <section v-if="overview.pools.length" class="card">
        <header class="card__head"><h2>ZFS pools</h2></header>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Pool</th>
                <th scope="col">Health</th>
                <th scope="col" class="wide">Used</th>
                <th scope="col" class="num">Free</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="pool in overview.pools" :key="pool.name">
                <th scope="row">{{ pool.name }}</th>
                <td>
                  <span :class="['badge', pool.health === 'ONLINE' ? 'ok' : 'bad']">{{ pool.health }}</span>
                </td>
                <td class="wide"><UsageBar :label="pool.name" :percent="pool.used_percent" :size="pool.size" /></td>
                <td class="num">{{ bytes(pool.free) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="overview.arrays.length" class="card">
        <header class="card__head"><h2>RAID arrays</h2></header>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Array</th>
                <th scope="col">Level</th>
                <th scope="col">State</th>
                <th scope="col" class="wide">Disks</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in overview.arrays" :key="a.name">
                <th scope="row" class="mono">{{ a.name }}</th>
                <td>{{ a.level || 'unknown' }}</td>
                <td>
                  <span :class="['badge', a.state === 'ok' && !a.failed ? 'ok' : 'bad']">{{ a.state }}</span>
                </td>
                <td class="wide">{{ disks(a) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="overview.filesystems.length" class="card">
        <header class="card__head"><h2>Filesystems</h2></header>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Mounted on</th>
                <th scope="col" class="wide">Used</th>
                <th scope="col" class="num">Free</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="fs in overview.filesystems" :key="fs.mount">
                <th scope="row">
                  <span class="mono">{{ fs.mount }}</span>
                  <span class="sub">{{ fs.type }} on {{ fs.device }}</span>
                </th>
                <td class="wide"><UsageBar :label="fs.mount" :percent="fs.used_percent" :size="fs.size" /></td>
                <td class="num">{{ bytes(fs.free) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </div>

    <div class="grid grid--hw">
      <section v-if="overview.hardware" class="card">
        <header class="card__head"><h2>Processor</h2></header>
        <div class="card__body hw">
          <p class="hw__name">
            {{ overview.hardware.cpu.model || 'Unknown processor' }}
            <span class="sub">{{ overview.hardware.cpu.cores }} cores, {{ overview.hardware.cpu.threads }} threads</span>
          </p>
          <div v-if="overview.hardware.cpu.usage !== undefined" class="meter">
            <div class="bar" role="meter" :aria-valuenow="overview.hardware.cpu.usage" aria-valuemin="0" aria-valuemax="100" aria-label="Processor busy">
              <div :class="['bar__fill', { 'bar__fill--full': overview.hardware.cpu.usage >= 90 }]" :style="{ width: `${overview.hardware.cpu.usage}%` }" />
            </div>
            <span class="bar__text">{{ Math.round(overview.hardware.cpu.usage) }}% busy over the last seconds</span>
          </div>
          <dl class="hw__facts">
            <div>
              <dt>Load</dt>
              <dd :class="{ 'warn-text': overview.hardware.cpu.load[0] > overview.hardware.cpu.threads }">
                {{ overview.hardware.cpu.load.map((l) => l.toFixed(2)).join(' · ') }}
                <span class="muted small">1, 5, 15 minutes; {{ overview.hardware.cpu.threads }} is fully busy</span>
              </dd>
            </div>
            <div v-if="overview.hardware.cpu.temp !== undefined">
              <dt>Temperature</dt>
              <dd :class="heat(overview.hardware.cpu.temp, overview.hardware.cpu.high)" :title="overview.hardware.cpu.sensor">
                {{ Math.round(overview.hardware.cpu.temp) }} °C
                <span v-if="overview.hardware.cpu.high" class="muted small">limit {{ overview.hardware.cpu.high }} °C</span>
              </dd>
            </div>
            <div v-if="overview.hardware.cpu.mhz">
              <dt>Clock</dt>
              <dd>
                {{ ghz(overview.hardware.cpu.mhz) }}
                <span v-if="overview.hardware.cpu.max_mhz" class="muted small">up to {{ ghz(overview.hardware.cpu.max_mhz) }}</span>
              </dd>
            </div>
          </dl>
          <div v-if="history" :class="['hw-charts', { 'is-loading': histLoading }]">
            <TimeChart label="Busy" :times="history.times" :series="cpuSeries" :format="pct" :max="100" />
            <TimeChart v-if="history.temp" label="Temperature" :times="history.times" :series="tempSeries" :format="deg" />
          </div>
          <p v-if="!overview.hardware.gpus.length" class="muted small">
            No graphics chip found: apps that convert video, such as Jellyfin, do it on the processor.
          </p>
        </div>
      </section>

      <section v-if="overview.hardware?.gpus.length" class="card">
        <header class="card__head"><h2>Graphics</h2></header>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Chip</th>
                <th scope="col" class="wide">Busy</th>
                <th scope="col" class="num">Memory</th>
                <th scope="col" class="num">Temperature</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="g in overview.hardware.gpus" :key="g.slot">
                <th scope="row">
                  {{ g.name }}
                  <span class="sub">{{ gpuSub(g) }}</span>
                  <span v-if="g.render" class="sub">For apps: <span class="mono">{{ g.render }}</span></span>
                </th>
                <td class="wide">
                  <div v-if="g.usage !== undefined" class="meter">
                    <div class="bar" role="meter" :aria-valuenow="g.usage" aria-valuemin="0" aria-valuemax="100" :aria-label="`${g.name} busy`">
                      <div class="bar__fill" :style="{ width: `${g.usage}%` }" />
                    </div>
                    <span class="bar__text">
                      {{ Math.round(g.usage) }}%<template v-if="g.power !== undefined">, {{ Math.round(g.power) }} W</template>
                    </span>
                  </div>
                  <span v-else-if="g.mhz" class="small">{{ g.mhz }} MHz<span v-if="g.max_mhz" class="muted"> of {{ g.max_mhz }}</span></span>
                  <span v-else class="muted">–</span>
                </td>
                <td class="num">
                  <template v-if="g.mem_total">{{ bytes(g.mem_used ?? 0) }} <span class="muted small">of {{ bytes(g.mem_total) }}</span></template>
                  <span v-else class="muted">–</span>
                </td>
                <td class="num">
                  <span v-if="g.temp !== undefined" :class="heat(g.temp)">{{ Math.round(g.temp) }} °C</span>
                  <span v-else class="muted">–</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="card__body hw">
          <div v-if="history?.gpus.length" :class="{ 'is-loading': histLoading }">
            <TimeChart label="Busy" :times="history.times" :series="gpuSeries" :format="pct" :max="100" legend />
          </div>
          <p class="muted small">
            An app reaches a chip through its device under For apps, such as Jellyfin for converting video in hardware. Drivers, firmware and
            what each chip converts are under <a href="#system/graphics">System, Graphics</a>.
          </p>
        </div>
      </section>

      <section v-if="mem?.total" class="card">
        <header class="card__head"><h2>Memory</h2></header>
        <div class="card__body hw">
          <p class="hw__name">
            {{ bytes(mem.total) }}
            <span class="sub">{{ bytes(mem.available + mem.zfs) }} free to use: free memory plus the caches the system gives back</span>
          </p>
          <div class="segbar" role="img" :aria-label="memParts.map((p) => `${p.name} ${bytes(p.value)}`).join(', ')">
            <span v-for="p in memParts.filter((q) => q.value > 0)" :key="p.key" :style="{ flex: `${p.value} 0 0`, background: p.color }" />
          </div>
          <ul class="parts">
            <li v-for="p in memParts" :key="p.key">
              <span class="swatch" :style="{ background: p.color }" />
              <span>{{ p.name }}<span v-if="p.note" class="sub">{{ p.note }}</span></span>
              <span>{{ bytes(p.value) }}</span>
              <span class="share">{{ share(p.value) }}</span>
            </li>
          </ul>
          <template v-if="board?.modules.length">
            <p class="small">{{ moduleSummary }}</p>
            <div class="table-wrap">
              <table class="modules">
                <thead>
                  <tr>
                    <th scope="col">Slot</th>
                    <th scope="col" class="num">Size</th>
                    <th scope="col">Type</th>
                    <th scope="col" class="num">Speed</th>
                    <th scope="col">Module</th>
                    <th scope="col" class="num">Rank</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="m in board.modules" :key="m.slot">
                    <th scope="row" class="mono small">{{ m.slot }}</th>
                    <td class="num">{{ bytes(m.size) }}</td>
                    <td>{{ [m.type, m.form].filter(Boolean).join(' ') || '–' }}</td>
                    <td class="num" :title="m.max_speed && m.max_speed !== m.speed ? `The module reports ${m.max_speed} MT/s` : undefined">
                      {{ m.speed ? `${m.speed} MT/s` : '–' }}
                    </td>
                    <td>{{ [m.manufacturer, m.part].filter(Boolean).join(' ') || '–' }}</td>
                    <td class="num">{{ m.rank || '–' }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>
          <p v-if="mem.swap_total" class="small">
            Swap {{ bytes(mem.swap_used) }} of {{ bytes(mem.swap_total) }} in use
            <span class="muted">: memory moved to disk when it runs short; a lot in use slows everything down.</span>
          </p>
          <div v-if="history" :class="{ 'is-loading': histLoading }">
            <TimeChart label="Memory in use" :times="history.times" :series="memSeries" :format="bytes" :max="history.total" stacked />
          </div>
        </div>
      </section>
    </div>

    <div class="grid">
      <section v-if="!error && shownNotes.length" class="card">
        <header class="card__head">
          <h2>Good to know</h2>
          <div class="actions">
            <button v-if="hiddenCount" type="button" class="ghost compact small" @click="showAll">Show {{ hiddenCount }} hidden</button>
            <button type="button" class="ghost compact notes-hide-all" title="Hide all" aria-label="Hide all notes" @click="hideAll">
              <Icon name="cross" />
            </button>
          </div>
        </header>
        <div class="card__body">
          <ul class="notes">
            <li v-for="note in shownNotes" :key="note">
              <button type="button" class="ghost compact note__close" title="Hide" :aria-label="`Hide: ${note}`" @click="hide(note)">
                <Icon name="cross" />
              </button>
              {{ note }}
            </li>
          </ul>
        </div>
      </section>
    </div>
  </template>

  <p v-else-if="!error" class="muted">Reading the state of this NAS…</p>
</template>
